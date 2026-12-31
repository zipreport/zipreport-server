# Security

zipreport-server relies on Chrome to render artifacts into PDF. It runs any scripts your template contains, and pages
may load public external resources (CDN fonts, scripts, images); internal destinations are blocked by the per-job
egress proxy described below. This may still pose a security risk in some environments. The daemon also creates
ephemeral HTTP servers on localhost as part of the rendering process.

- Each render job runs in a fresh browser context. Cookies, storage, service workers and the HTTP cache do not
  survive between jobs, so remote assets (CDN fonts, scripts, images) are downloaded again for every job.
- With `js_event=false`, the PDF is printed after page load plus the fixed `settling_time`. A slower remote asset
  can therefore be missing from the output with no error. Reports that depend on remote assets should use
  `js_event=true` and signal `zpt-view-ready` once their assets have loaded, or raise `settling_time`.
- Chrome runs with site isolation enabled, which separates cross-site frames into their own processes. This protects
  only when Chrome's sandbox is on. Chrome runs with `--no-sandbox` in containers (Docker, Podman, Kubernetes) and when
  `CI=true` or `GITHUB_ACTIONS=true`, so keeping the bundled Chrome version current is the protection there. Site isolation also runs more renderer processes
  per job, so container memory limits may need raising.
- Each job's browser traffic, loopback included, goes through a per-job egress proxy. It resolves names itself and
  refuses a destination if any resolved address is loopback, link-local, private, otherwise non-public, or belongs to
  a local interface. Public hosts, the job's own server and hosts permitted by `zipReport.egressAllow` (CIDRs or
  exact `host:port`) work. No `egressAllow` entry can open, on loopback and local addresses, other jobs' render
  ports (the job's own server is reached through its `localhost:PORT` name), the job's own proxy port, the API port
  or, if enabled, the metrics port. Allowing loopback ranges (e.g. `127.0.0.0/8`) still exposes other local services,
  including other jobs' egress proxies and Chrome's DevTools port. An entry covering Kubernetes Service/pod or Docker
  bridge CIDRs can reach this or other replicas' API and metrics ports through non-local addresses, which the
  hard-deny list does not cover. If the page does not reach its own server through the proxy, the job fails.
- With `zipReport.upstreamProxy` set, public traffic is chained through the operator's proxy, by vetted IP by
  default (`resolve: "local"`), so the rules above still hold; destinations admitted only by `egressAllow` stay direct.
  `resolve: "upstream"` hands the proxy host names instead and moves the security boundary to the upstream proxy: it
  needs destination ACLs there and must never be used with a proxy sharing this server's network namespace. See
  [Upstream proxy](configuration.md#upstream-proxy).
- Chrome's own background requests (for example `www.google.com:443`) pass through the same proxy and follow the same
  rules: refused, and counted in the "blocked network requests" warning logged per job, when the name does not resolve
  or resolves to a non-public address; otherwise they go out (through `zipReport.upstreamProxy` when one is set). With
  `resolve: "upstream"`, a name that does not resolve locally is handed to the upstream instead.
- Residual risks of the egress proxy:
  - **WebRTC: pages can send STUN binding requests over UDP to arbitrary host:port, including internal addresses,
    outside the egress proxy (Chrome 159 ignores --force-webrtc-ip-handling-policy here). Only a network-level egress
    policy (Docker network rules, Kubernetes NetworkPolicy, host firewall) closes this.**
  - DNS prefetch and preconnect resolve names through the server's resolver (the query leaks, nothing is fetched),
    and the proxy's own lookups are a DNS channel for data leaving the server.
  - AIA certificate fetches and WebTransport (HTTP/3 over UDP) may not use the proxy.
  - Strict deployments still need a network-layer egress policy.
- The proxy listens on an ephemeral `127.0.0.1` port. The default `baseHttpPort` (22000) lies below the Linux ephemeral
  range (32768-60999); if you set it inside that range, reserve the render ports with
  `sysctl net.ipv4.ip_local_reserved_ports=<baseHttpPort>-<baseHttpPort+concurrency-1>` to avoid bind clashes.
- `ignore_ssl_errors` applies only to the report page's own frames. Requests made by service workers or web
  workers are always certificate-checked.

The configuration side (secrets, TLS keys, file permissions) is in
[Configuration](configuration.md#security-considerations).
