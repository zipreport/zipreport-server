# AGENTS.md

How ZipReport Server works, for LLMs and coding agents that change this repository or integrate with it.
`CLAUDE.md` has the package map and the list of test files; `README.md` is the user manual.

## What it is

A Go daemon with one endpoint. A client uploads a ZIP archive (a `.zpt` file) with HTML, CSS, JS and images; the server
opens it in headless Chrome and returns the page as a PDF. The content is untrusted: templates run their own scripts.
Most of the unusual code exists to contain that.

## Using the API

```shell
curl -X POST http://localhost:6543/v2/render \
  -H "X-Auth-Key: $ZIPREPORT_API_KEY" \
  -F "report=@report.zpt" -F "page_size=A4" -F "margins=standard" -o output.pdf
```

- `report`, `page_size` and `margins` are mandatory. The HTML entry file defaults to `report.html`; set another with
  `script`. All fields, defaults and limits are in the README under "Available endpoints".
- Success is 200 with `Content-Type: application/pdf`. Errors: 400 (invalid field or archive), 401 (missing or wrong
  key), 413 (body over 128 MiB), 500 (the render failed or timed out). 400, 413 and 500 return `{"error": "..."}` with a
  generic message; the cause is only in the server log. Send a UUID in `X-Request-ID` to find it there.
- Pages with dynamic content: send `js_event=true` and have the top-level page call `console.log("zpt-view-ready")` when
  it is done. A signal from a cross-site iframe is not seen. If the signal never comes, the PDF is printed anyway after
  `timeout_js`.
- `css_page_size=true` makes the document's `@page` size and margins win over `page_size` and `margins`.
- Pages can load public URLs, but not private or local ones, unless the operator allows them in `zipReport.egressAllow`.

## Life of a render job

1. `internal/apiserver/endpoints.go` (`renderAction`) limits the body, and `render_job.go` (`buildRenderJob`) validates
   the form and clamps timeouts.
2. `pkg/render/engine.go` (`Engine.RenderJob`) starts the job deadline (`timeout_job`). Waiting for a slot counts against
   it, and a client that disconnects cancels the job.
3. `pkg/zpt` provides a slot and starts an HTTP server on loopback that serves only this archive.
4. `pkg/egress` starts a proxy for this job. It resolves names itself and refuses loopback, private, link-local and other
   non-public addresses.
5. The engine takes a browser from the pool and creates a fresh browser context whose only proxy is the job's.
6. The page loads through that proxy, and is printed after `settling_time` or after the `zpt-view-ready` signal.
7. Cleanup runs in deferred functions: page, context, browser (back to the pool, or discarded), proxy, server.

Chrome runs in one of two modes, chosen by `needsNoSandbox()`:

| Mode | When | A pooled "browser" is |
|---|---|---|
| Shared | containers and CI | a connection to one Chrome process that runs with `--no-sandbox` |
| Dedicated | everywhere else | its own sandboxed Chrome process |

Code that closes, replaces or counts browsers must be right in both.

The browser is the pinned Chrome unless `zipReport.browserPath` (or `ZIPREPORT_BROWSER`) names another one, such as
zchromium, which prints more of CSS paged media. The pin of the zchromium image is in `Dockerfile.zchromium`.

## Rules that must keep holding

- **All job traffic goes through the job's own proxy.** Never create a page outside its job context, and never start
  Chrome with a process-wide proxy switch.
- **A job's proxy port is not freed while its browser context may still exist.** Otherwise a later job's proxy could get
  the port and serve the old page's traffic. That is what `Retire`, `DenyAll` and `disposeGrace` are for.
- **The order of checks in `Proxy.plan` is the security property.** Do not reorder them. Only vetted addresses are dialled;
  names are not resolved again.
- **Jobs share nothing**: no cookies, storage, cache or certificate settings. Never call `Close()` on a pooled browser to
  clean up one job.
- **Every slot taken is returned**, also on error. After a failure to get a browser or a discard, put `nil` in the pool.
- **Every call to Chrome has a deadline.** Chrome can die, or stop answering while its socket stays open.
- **Deferred functions in `RenderJob` depend on their order.** The proxy's cleanup reads `browserOK` and `disposed`, which
  later defers set.
- **Never log secrets**: not the API key, nor the upstream proxy URL, which can contain a password.
- `ShutdownTimeout` (8 s) stays below the 10 s that `docker stop` allows.

## Working on the code

```shell
make build        # binaries in bin/
make test-short   # no Chrome needed; run this first
make fmt lint     # gofmt, golangci-lint and govulncheck, versions checked
```

Run anything that starts Chrome in a container:

```shell
docker build -f Dockerfile.test -t zipreport-test .
docker run --rm -v "$(pwd)/test:/app/test" zipreport-test
```

- **Do not run the full suite on a machine where you or the user have Chrome open.** Some tests kill every process with a
  `--remote-debugging-port` argument.
- Rebuild the test image after changing `pkg/` or `internal/`: only `test/` is mounted.
- Tests run one package at a time (`-p 1`) because they use fixed port ranges. Do not run two suites at once on one host.
- `TestSquid_*` run only with `make test-upstream`. Dedicated-mode tests skip in containers and run in CI's
  `test-dedicated` job.
- A bug fix comes with a test that fails without it. Do not change product code only to make a test pass.

When you change something, also update:

| Change | Also update |
|---|---|
| A config option | `internal/config.go`, `config/config.complete.json`, `docs/configuration.md` |
| An API field or limit | the README's endpoint table, `internal/apiserver/render_job_test.go` |
| The Chrome version | `Version` and every hash in `checksums` (`pkg/browser/browser.go`), `test/browser_test.go` |
| A dependency, the Go version or the Chrome version | `SBOM.md`, with `make sbom` |
| The zchromium version | `make update-zchromium`, `make sbom`, then run `make test-zchromium` |
| Behaviour users notice | `CHANGELOG.md` under `[Unreleased]`; `docs/migration-guide.md` if they must act |

New source, script, build and workflow files start with an `SPDX-License-Identifier: MIT` comment (after the `#!` line, if
any).

Commit messages follow `type(scope): summary`, for example `fix(render): replace dead pooled browsers`. Work goes to
`development` and reaches `master` through a pull request.

## Releasing

A `v*` tag publishes: CI, then the SBOMs, then the Docker image (scanned, and tried with a real render), then the GitHub
release. Before tagging, set `Version` in `cmd/zipreport-server/main.go`, give the changelog section its version, bump the
`wolfi-base` digest in both Dockerfiles, and run `make update-zchromium` and `make sbom`. The release also publishes an
image with zchromium. Details are in `.github/workflows/README.md`. Agents must not tag, push or publish unless the user
asks.
