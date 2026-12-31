# Development

Building from source requires Go 1.27.5 or newer (see `go.mod`).

## Build Binaries

```shell
# Build all binaries (zipreport-server and browser-update)
make build

# Or just build
make
```

Binaries will be created in `./bin/`:
- `bin/zipreport-server` - Main server binary
- `bin/browser-update` - Browser download utility (fetches the pinned Chrome for Testing build for the current platform)

## Updating the Chrome Version

The pinned Chrome for Testing build is the `Version` constant in `pkg/browser/browser.go`. To bump it, set it to the
Stable entry of [`last-known-good-versions.json`](https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions.json),
update the SHA-256 of every platform's zip in the `checksums` map next to it (downloads that do not match are refused,
including the one in the Docker build), update the expected URLs and `chrome-<Version>` directory in
`test/browser_test.go`, and rebuild. The cache directory is named after the version
(`~/.cache/rod/browser/chrome-<Version>`), so a bump never reuses a stale binary. The server uses this pinned
build unless `zipReport.browserPath` names another browser; the `bin=` option of rod's `rod` environment variable is
ignored.

A weekly check opens an issue when the released Chrome or zchromium is two major versions behind Chrome Stable; a fix
reaches users only with a new release.

## Building the zchromium image

To build the image yourself, or to move to a newer zchromium:

```shell
make docker-zchromium     # zipreport-server:<version>-zchromium; add ZCHROMIUM=<archive> to use an archive of your own
make update-zchromium     # pin the newest zchromium release in Dockerfile.zchromium, by version and SHA-256
make test-zchromium       # the full test suite with zchromium, in a container
```

[benchmark/](../benchmark/README.md) compares its speed and output with the pinned Chrome.

## Generate Self-Signed Certificates

```shell
# Generate certificates in config/ssl/ (the paths used in the TLS example in docs/docker.md)
cd config
./generate_certs.sh

# Or using make; this writes to cert/, so point apiServer.tlsCert/tlsKey at cert/server.crt and cert/server.key
make certificate
```

## Run Tests

```shell
# Tests that don't need Chrome (fast)
make test-short

# Full suite, including browser-based tests (needs a Chrome that can start; same as `make test`)
make test-integration

# Upstream proxy tests against a real Squid in Docker (needs Docker and openssl; runs in a container)
make test-upstream

# Regenerate the .zpt test fixtures from their HTML sources
make test-fixtures
```

Browser-based tests fail on hosts where Chrome cannot start. To run the full suite in a container instead:

```shell
docker build -f Dockerfile.test -t zipreport-test .
docker run --rm -v "$(pwd)/test:/app/test" zipreport-test
```

## Format and Lint

```shell
make fmt

# Requires golangci-lint 2.15.0 (built with Go >= go.mod) and govulncheck 1.9.0; prints install commands if missing
make lint
```

## Run Server Locally

```shell
# Make sure you have a configuration file
cp config/config.sample.json config/config.json

# Set apiServer.authTokenSecret (e.g. openssl rand -hex 32), or export ZIPREPORT_API_KEY;
# the server refuses to start without a compliant secret

# Run the server; the pinned Chrome for Testing build is downloaded on first start if missing
./bin/zipreport-server -c config/config.json

# Or use the default config location (config/config.json)
./bin/zipreport-server

# Print all config options with their defaults
./bin/zipreport-server -sample-config
```
