# API reference

## How it works

The zipreport-server API receives a rendering request with an associated ZPT resource. For each rendering request,
zipreport-server launches an internal HTTP server to serve the ZPT content, and then instructs a Chrome instance to open
the temporary URL and render it to PDF.

The PDF is printed either after the page load event plus a settling time in milliseconds (the default behavior), or
once the page writes `zpt-view-ready` to the JS console (or `timeout_js` expires). With the console approach, a page
that signals after drawing its dynamic content (such as canvas elements) gets that content in the PDF.

## Authentication

zipreport-server performs header-based authentication using the token specified in your configuration file (`apiServer.authTokenSecret`). Clients must pass the authentication token in the header named by `apiServer.authTokenHeader` (default `X-Auth-Key`).

### Environment Variable Override

The API key can also be set via the `ZIPREPORT_API_KEY` environment variable, which takes precedence over the config file. This is useful for Docker deployments:

```shell
# generate the key once and keep it: clients send it as the X-Auth-Key header
export ZIPREPORT_API_KEY="$(openssl rand -hex 32)"
docker run -p 6543:6543 -e ZIPREPORT_API_KEY ghcr.io/zipreport/zipreport-server:3.2.0
```

Likewise `ZIPREPORT_UPSTREAM_PROXY` overrides `zipReport.upstreamProxy.url`, so an upstream proxy password can stay out
of the config file.

Example:

```shell
curl -X POST http://localhost:6543/v2/render \
  -H "X-Auth-Key: $ZIPREPORT_API_KEY" \
  -F "report=@report.zpt" \
  -F "page_size=A4" \
  -F "margins=standard" \
  -o output.pdf
```

Without authentication, requests will receive `401 Unauthorized`.

## Available endpoints

### [POST] /v2/render

**Format:** multipart/form-data

**Fields:**

| Field             | Mandatory | Description                                                   |
|-------------------|-----------|---------------------------------------------------------------|
| report            | Yes       | Report file                                                   |
| page_size         | Yes       | Page size, case-sensitive (A5/A4/A3/Letter/Legal/Tabloid)     |
| margins           | Yes       | Margin type: none (0), minimal (0.2in), standard (0.4in), custom |
| margin_left       | No        | Margin in inches, used only if margins=custom (default 0)     |
| margin_right      | No        | Margin in inches, used only if margins=custom (default 0)     |
| margin_top        | No        | Margin in inches, used only if margins=custom (default 0)     |
| margin_bottom     | No        | Margin in inches, used only if margins=custom (default 0)     |
| landscape         | No        | If true, print in landscape                                   |
| script            | No        | Main html file (default report.html)                          |
| settling_time     | No        | Settling time, in ms (default 200ms, see below)               |
| timeout_job       | No        | Job timeout, in seconds (default 120s, see below)             |
| timeout_js        | No        | JavaScript event timeout, in seconds (default 30s, see below) |
| js_event          | No        | If true, wait for the javascript event (see below)            |
| ignore_ssl_errors | No        | If true, ssl errors in referenced resources will be ignored   |
| css_page_size     | No        | If true, the `@page` size and margins of the document win over the request (default false) |

**Limits**

Out-of-range values are clamped, not rejected: `settling_time` 0-30000 ms, `timeout_job` 1-600 s, `timeout_js`
1-300 s (so `timeout_job=0` means 1 s, not the default). A value that is not an integer (including one too large
for a 64-bit integer) falls back to the default. Booleans accept `1, t, T, TRUE, true, True` and
`0, f, F, FALSE, false, False`; anything else is treated as the default. The `margin_*` values must be finite
and non-negative; a non-numeric, non-finite or negative value is rejected with 400 whatever the margin type. With
`margins=custom`, left+right must not exceed the page width and top+bottom the page height (as oriented), otherwise 400.
Request bodies over 128 MiB are rejected with 413.

**settling_time** (default: 200)

Value in ms to wait after the page load event before printing the report. This setting is ignored if
js_event is enabled.

**timeout_job** (default 120)

Total time, in seconds, for the job: waiting for a free render slot, loading the page, settling_time or the
JavaScript event wait, and printing. A job that exceeds it fails.

**timeout_js** (default 30)

Time to wait, in seconds, for the javascript event to be triggered, before generating the
report anyway. Requires js_event to be true. If `timeout_job` runs out first, the job fails instead.

**js_event**

If true, the system will wait up to timeout_js for a specific console message before
generating the PDF. This allows for dynamic pages to signal when DOM manipulation is finished.

Triggering example:

```html
<script>
  (function () {
    // signal end of composition
    console.log("zpt-view-ready");
  })();
</script>
```

## Optional metrics endpoint (disabled by default)

### [GET] /metrics

Prometheus metrics endpoint, enabled with `zipReport.enableMetrics`. In Docker, set `prometheus.host` to `0.0.0.0` in
your mounted config; see [Configuration](configuration.md) for exposure caveats.

Besides the default internal Go metrics, the following are provided:

| metric                | type      | description                                                          |
|-----------------------|-----------|----------------------------------------------------------------------|
| total_requests        | counter   | Authenticated conversion requests (including ones rejected with 400/413) |
| total_request_success | counter   | Conversions that returned a PDF                                      |
| total_request_error   | counter   | Conversions that failed during rendering (excludes 400/401/413)      |
| conversion_time       | histogram | Elapsed conversion time histogram, in seconds. Buckets from 1 s to 600 s (the maximum job timeout); only successful conversions are observed. |
| current_http_servers  | gauge     | Current internal HTTP server count                                   |
| current_browsers      | gauge     | Browser connections in the pool (in containers they share one Chrome process) |
