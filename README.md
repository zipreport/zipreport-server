# zipreport-server

[![Go Version](https://img.shields.io/github/go-mod/go-version/zipreport/zipreport-server)](https://go.dev/)
[![License](https://img.shields.io/github/license/zipreport/zipreport-server)](https://github.com/zipreport/zipreport-server/blob/master/LICENSE)
[![CI](https://github.com/zipreport/zipreport-server/actions/workflows/ci.yml/badge.svg)](https://github.com/zipreport/zipreport-server/actions/workflows/ci.yml)
[![Release](https://github.com/zipreport/zipreport-server/actions/workflows/release.yml/badge.svg)](https://github.com/zipreport/zipreport-server/actions/workflows/release.yml)

An HTTP service that turns HTML into PDF. Send it a ZIP file with a page and its CSS, JavaScript, fonts and images; it
opens the page in headless Chrome and returns the PDF.

It is the rendering server of the ZipReport reporting libraries for [Python](https://github.com/zipreport/zipreport) and
[Go](https://github.com/zipreport/zipreport-go), and works with any HTTP client. The server is written
in Go, on top of [rod](https://github.com/go-rod/rod).

- **Real browser output:** current Chrome, with JavaScript, web fonts and SVG. Pages can signal when they are done drawing.
- **Made for untrusted templates:** each job gets its own browser context and its own network proxy, which blocks
  internal addresses.
- **Predictable under load:** a fixed number of render slots, a time limit for each job, and recovery when Chrome
  crashes or hangs.
- **Easy to run:** one container for amd64 and arm64, one JSON file for the configuration, Prometheus metrics.
- **Books and long reports:** an optional image with [zchromium](#zchromium-for-books-and-long-reports) adds footnotes,
  running headers and page references in plain CSS.

## Quick start

Start the server. It needs an API key of at least 32 characters:

```shell
export ZIPREPORT_API_KEY="$(openssl rand -hex 32)"   # keep it: clients send it with every request
docker run -d -p 6543:6543 -e ZIPREPORT_API_KEY ghcr.io/zipreport/zipreport-server:latest
```

Pack a page and render it:

```shell
echo '<h1>Hello</h1><p>My first report.</p>' > report.html
zip report.zpt report.html

curl -X POST http://localhost:6543/v2/render \
  -H "X-Auth-Key: $ZIPREPORT_API_KEY" \
  -F "report=@report.zpt" \
  -F "page_size=A4" \
  -F "margins=standard" \
  -o report.pdf
```

### From Python or Go

The ZipReport libraries fill Jinja templates with your data, pack them with their images, and send them to this server:

| Language | Library | Install |
|---|---|---|
| Python | [zipreport](https://github.com/zipreport/zipreport), 2.0.0 or newer | `pip install zipreport-lib` |
| Go | [zipreport-go](https://github.com/zipreport/zipreport-go) | `go get github.com/zipreport/zipreport-go` |

## API

`POST /v2/render`, as `multipart/form-data`, with the key in the `X-Auth-Key` header. The most used fields:

| Field | Description |
|---|---|
| `report` | The ZIP file. Required |
| `page_size` | `A5`, `A4`, `A3`, `Letter`, `Legal` or `Tabloid`. Required |
| `margins` | `none`, `minimal`, `standard` or `custom`. Required |
| `landscape` | `true` for landscape |
| `script` | The HTML file to open (default `report.html`) |
| `js_event` | `true` to print when the page calls `console.log("zpt-view-ready")`, for pages that draw with JavaScript |
| `css_page_size` | `true` to let the `@page` size and margins of the document win |

The answer is the PDF, or a JSON error. The [API reference](./docs/api.md) has all fields, limits, time limits and
metrics.

## zchromium, for books and long reports

Chrome prints web pages well, but knows little of what a book or an annual report needs.
[zchromium](https://github.com/zipreport/zchromium) is a Chromium with those parts of CSS built in. The server can run it
instead of Chrome; the API stays the same.

| | Chrome | zchromium |
|---|---|---|
| Page sizes, margin boxes, "page 3 of 12" | Yes | Yes |
| Footnotes at the bottom of the page | No | Yes |
| Headers that repeat the current chapter title | No | Yes |
| Page numbers in a table of contents, with dotted leaders | No | Yes |
| Chapters that start on a right-hand page, with a blank page before | No | Yes |
| Platforms | amd64, arm64 | amd64 only |

- **No polyfill:** with Chrome these need a script such as [paged.js](https://pagedjs.org) in every template. With zchromium
  they are plain CSS.
- **Ordinary reports look the same:** the invoices, tables, charts and long texts of our [benchmark](./benchmark/README.md)
  print as they do with Chrome.

```html
<style>
  @page {
    @top-left { content: string(chapter); }
    @bottom-right { content: counter(page) " / " counter(pages); }
  }
  h1    { string-set: chapter content(); break-before: right; }
  .note { float: footnote; }
  .toc a::after { content: leader(dotted) target-counter(attr(href), page); }
</style>
<p class="toc"><a href="#one">Chapter one</a></p>
<h1 id="one">Chapter one</h1>
<p>It has a note.<span class="note">At the foot of the page.</span></p>
```

Use the image tag `latest-zchromium` (from 3.2.0) and send `css_page_size=true`. zchromium is young, so
check your own documents before you switch. Setup is in [Docker](./docs/docker.md#image-with-zchromium), and all features
are in its [feature list](https://github.com/zipreport/zchromium/blob/main/FEATURES.md).

## Configuration

The Docker image works with only `ZIPREPORT_API_KEY`. For anything else, such as TLS, the number of render slots, access to
internal hosts, an outbound proxy or metrics, mount a `config.json`: see [Docker](./docs/docker.md) and the
[configuration reference](./docs/configuration.md).

## Security

Reports run their own scripts in Chrome, so treat templates from others as untrusted code. The server isolates jobs from
each other and blocks internal network addresses, but two limits matter:

- In containers Chrome runs without its sandbox. **Keep the image current:** fixes for Chrome reach you only with a new
  release.
- **WebRTC can send UDP packets past the proxy, also to internal addresses.** Only a network policy (Docker network rules,
  Kubernetes NetworkPolicy, host firewall) stops that.

Read [Security](./docs/security.md) before you render content from others.

## Upgrading

**To 3.2.0:** no configuration change is needed from 3.0.0 or later. From versions before 3.1.1 it is recommended for
everyone: it fixes a Chrome vulnerability that is exploited in the wild (CVE-2026-125350).

**To 3.0.0:** it has breaking changes, among them a mandatory API key and blocked internal addresses.

What to do for each version is in the [migration guide](./docs/migration-guide.md), and for 2.x in
[Upgrading within 2.x](./docs/migration-2.x.md). All changes are in the [changelog](./CHANGELOG.md).

## Documentation

| | |
|---|---|
| [API reference](./docs/api.md) | Fields, limits, JavaScript pages, authentication, metrics |
| [Docker](./docs/docker.md) | Images and tags, custom configuration, TLS, Compose, zchromium |
| [Configuration](./docs/configuration.md) | Every option, with examples |
| [Security](./docs/security.md) | What is isolated, what is not, and what to add around it |
| [Migration guide](./docs/migration-guide.md) | Upgrading to 3.x; [2.x](./docs/migration-2.x.md) |
| [Development](./docs/development.md) | Building, testing, updating Chrome |
| [AGENTS.md](./AGENTS.md) | How the server works inside, for coding agents and contributors |

## Building from source

Requires Go 1.27.5 or newer:

```shell
make build        # bin/zipreport-server and bin/browser-update
make test-short   # tests that do not need Chrome
```

More in [Development](./docs/development.md).

## Sponsors

The [ZipReport Project](https://github.com/zipreport/) is sponsored exclusively by [BlackShield](https://blackshield.pt)

## License

MIT License - see [LICENSE](./LICENSE). Third-party components and their licenses are listed in [SBOM.md](./SBOM.md).
