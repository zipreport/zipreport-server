# Upgrading from 3.1.1 to 3.2.0

There are no breaking changes and no configuration change is needed. From an earlier version, also read the sections below.

**Docker:** pull the new image. If you pin a version, change it to `3.2.0`.

**New, and off by default:**

- An image with [zchromium](docker.md#image-with-zchromium) for books and long reports, `3.2.0-zchromium` (amd64 only).
- `zipReport.browserPath`, or `ZIPREPORT_BROWSER`, runs another Chromium binary instead of the pinned Chrome; see
  [Configuration](configuration.md#zipreport).
- The request field `css_page_size=true` lets the `@page` size and margins of the document win over the request.

See [CHANGELOG.md](../CHANGELOG.md) for the full list.

---

# Upgrading from 3.0.0 or 3.1.0 to 3.1.1

There are no breaking changes and no configuration change is needed. Upgrading is recommended for every deployment that
renders third-party content: 3.1.1 updates Chrome, Go and the Docker base image to fix known vulnerabilities, including
CVE-2026-125350 in Chrome, which is exploited in the wild. When upgrading from 2.4.x, also read the 3.0.0 section below.
For older versions, start with [Upgrading within 2.x](migration-2.x.md).

**Docker:** pull the new image. If you pin a version, change it to `3.1.1`.

**Installs without Docker:**

- The server uses Chrome for Testing 159.0.8154.112. If it is missing, it is downloaded from
  `storage.googleapis.com/chrome-for-testing-public` on first start. On a host without that access, run
  `bin/browser-update` where there is access and copy `chrome-159.0.8154.112` to the server user's `~/.cache/rod/browser/`.
- The old `~/.cache/rod/browser/chrome-156.0.8078.47` directory is no longer used and can be deleted.
- Earlier versions left `multipart-*` files in the temp directory (`$TMPDIR`, or `/tmp`) after uploads over 32 MiB. They
  are not removed automatically: stop the server, then delete the ones it owns.
- Building from source requires Go 1.27.5.

**Log parsers:** the `pretty` log format now escapes control characters, so a multi-line message, such as browser console
output, is one line. The `json` format is unchanged.

**New since 3.0.0:** version 3.1.0 added `zipReport.upstreamProxy`, which sends public traffic through your own HTTP(S)
proxy; see [Upstream proxy](configuration.md#upstream-proxy). A job that runs out of time, or whose client disconnects,
during navigation, page load or printing now fails with `render job timed out` or `render job cancelled` instead of a raw
browser error.

See [CHANGELOG.md](../CHANGELOG.md) for the full list.

---

# Upgrading from 2.4.x to 3.0.0

Version 3.0.0 contains breaking changes. Read every item before upgrading; images tagged `latest` include
them. `v2.4.1` remains available for deployments that are not ready to move.

## 1. The API secret is mandatory

The server refuses to start unless `apiServer.authTokenSecret` (or the `ZIPREPORT_API_KEY` environment variable, which
overrides it) is:

- not empty after trimming whitespace;
- not padded with leading or trailing whitespace;
- not one of the placeholder values published in earlier sample configs and docs (for example `my-super-secret-token`,
  `your-secret`, `your-secure-random-token-here`, `<generate: openssl rand -hex 32>`);
- at least 32 characters long.

The shipped sample configs and the Docker image have an empty secret, so a container started without
`ZIPREPORT_API_KEY` (or a mounted config with a compliant secret) exits at startup.

```shell
export ZIPREPORT_API_KEY="$(openssl rand -hex 32)"   # keep it: clients send it as the X-Auth-Key header
docker run -p 6543:6543 -e ZIPREPORT_API_KEY zipreport-server:3.2.0
curl -H "X-Auth-Key: $ZIPREPORT_API_KEY" ...
```

## 2. Rendered pages only reach the network through the egress proxy

All browser traffic of a render job goes through a built-in per-job egress proxy.

- `HTTP_PROXY` / `HTTPS_PROXY` are **ignored** for rendered content. The egress proxy dials directly unless you
  configure `zipReport.upstreamProxy` (available from 3.1.0). If your deployment relied on an outbound
  proxy, external assets (CDN fonts, scripts, images) stop loading until you do.
- A Chrome that runs with a process-wide proxy switch (`--proxy-server`, `--proxy-pac-url`, `--no-proxy-server`) is
  **refused**, and the job fails, because such a browser could carry traffic the egress proxy never sees. Remove the
  switch from any custom launch arguments.
- Loopback, local-interface, private, link-local and cloud-metadata destinations (including host names that resolve to
  them) are blocked. Permit intranet asset hosts with `zipReport.egressAllow`, a list of CIDRs or exact `host:port`
  entries, for example `["10.20.0.0/16", "assets.intranet:443"]`. Always refused, on loopback and local addresses: the
  render-port range, the job's own proxy port, the API port and, if enabled, the metrics port. Allowing loopback ranges
  (e.g. `127.0.0.0/8`) also exposes other local services, including other jobs' egress proxies and Chrome's DevTools
  port; avoid it.

## 3. Listener failures now exit the process

If the API listener or the metrics listener cannot start (for example the port is in use), the process now logs the error
and exits with a non-zero status. Previously the error was logged and the process kept running without the listener.
Make sure your supervisor restarts the process or surfaces the failure.

## 4. Default `baseHttpPort` is 22000

`zipReport.baseHttpPort` now defaults to 22000 (was 42000), below the Linux ephemeral port range (32768-60999), so
outbound sockets can no longer take a report port. A config that sets `baseHttpPort` explicitly keeps its value. At startup
the server logs a warning when the configured range (`baseHttpPort` to `baseHttpPort + concurrency - 1`) overlaps the
ephemeral range; lower `baseHttpPort` or reserve the ports with
`sysctl net.ipv4.ip_local_reserved_ports=<lo>-<hi>`. If you publish or firewall these ports, update the rules.

## 5. API timeouts

| Setting | 3.0.0 |
|---|---|
| `apiServer.writeTimeout` | 720s default; a value of 0 or less falls back to 720 (2.4.x: 60s when omitted, shipped sample 600) |
| `apiServer.readTimeout` | 600s default; a value of 0 or less falls back to 600 |
| header read timeout | 15s, new, not configurable |
| idle keep-alive timeout | 60s, new, not configurable |

- `writeTimeout` covers the upload, so keep it at least `readTimeout`. After the upload is parsed the handler re-arms the
  write deadline to `timeout_job` + `writeTimeout`.
- `timeout_job` now includes the time a job waits for a free render slot.
- A client that disconnects cancels its job; the job stops at its next wait (slot wait, page creation, JS-event or
  settling wait) and its result reports `ErrJobCancelled`; navigation and PDF steps report the underlying context error (from 3.1.0, `render job
  timed out` or `render job cancelled`).
- Known limits: a client that half-closes its socket after sending the request cancels its own job, and disconnect
  detection only starts once the request body has been read to EOF.
- If your config sets `writeTimeout: 600`, it still works (it only needs to cover the upload, at least `readTimeout`); the default is 720.

## 6. Chrome for Testing 156 with site isolation

The bundled browser moves from Chromium ~131 to Chrome for Testing 156.0.8078.47 on all architectures, with site isolation
enabled.

- Expect higher memory use per job (more renderer processes); re-check container memory limits and `concurrency`.
- Cross-site iframes run out of process. A `console.log("zpt-view-ready")` emitted from a cross-site iframe is no longer
  seen by js_event mode and the job hits the JS timeout. Signal readiness from the top-level page.
- The `bin=` option of the `rod` environment variable is ignored; the browser is always the pinned build.

## 7. `enableHttpDebugging` now works

`zipReport.enableHttpDebugging` was a no-op. Configs that already set it to `true` start emitting one Info log line per
report-server request (capped per job). It needs `log.level` of `info` or lower; a startup warning is logged otherwise.

## 8. `zipReport` read and write timeouts now apply

`zipReport.readTimeoutSeconds` and `zipReport.writeTimeoutSeconds` (default 300 each) were ignored. They now set the read
and write timeouts of the per-job report servers that serve the ZIP contents to the browser. Slow assets that took longer
than these limits previously succeeded and may now fail; raise the values if needed.

## 9. Go 1.27.3 toolchain

Building from source requires Go 1.27.3 (`go.mod`); the Docker builder image is `golang:1.27.3`.

## 10. Images are published only for releases

Docker images are pushed only when a `v*` release tag is created: `latest` is the latest release (no longer the
default branch), and the `master`/`main` image tags are no longer updated. Pin `<version>`, `<major>.<minor>` or
`<major>` (e.g. `3.0.0`, `3.0`, `3`) instead of a branch tag.

## Other changes worth knowing

- Render jobs run in isolated, disposable browser contexts, `ignore_ssl_errors` is scoped to the job's page, and the
  browser HTTP cache no longer persists between jobs.
- Graceful stop drains in-flight renders for up to 8 seconds.
- Every log line includes a `hostname` field (`log.includeHostname`, default `true`).
- Podman and Kubernetes containers are detected like Docker (`--no-sandbox`, shared browser).

See [CHANGELOG.md](../CHANGELOG.md) for the full list.
