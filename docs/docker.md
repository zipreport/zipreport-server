# Running with Docker

Starting with version 2.3.0, zipreport-server uses a configuration file. The Docker image includes a default configuration, so you can run with just the `ZIPREPORT_API_KEY` environment variable for basic usage. Without `ZIPREPORT_API_KEY` (or a mounted config with a compliant `authTokenSecret`), the container refuses to start. For advanced configuration, mount a custom config file to `/app/config/config.json`.

## Multi-Platform Support

Docker images are built for both `linux/amd64` and `linux/arm64`. This enables running on:
- Intel/AMD servers and desktops (amd64)
- Apple Silicon Macs — M1/M2/M3/M4 (arm64)
- ARM64 cloud instances — AWS Graviton, Ampere, etc.

The correct image is selected automatically by Docker based on the host architecture. Both architectures use the same pinned Chrome for Testing build, downloaded from `storage.googleapis.com/chrome-for-testing-public`.

Both variants are functionally identical.

## Quick Start

```shell
# Build locally
docker build . --tag zipreport-server:3.1.1

# Run with API key from the exported variable (uses default config, HTTP only, no TLS)
export ZIPREPORT_API_KEY="$(openssl rand -hex 32)"
docker run -p 6543:6543 -e ZIPREPORT_API_KEY zipreport-server:3.1.1
```

## Production Deployment with Custom Configuration

Create `config/config.json` (see [config.sample.json](../config/config.sample.json) or [complete reference](configuration.md)):

```json
{
  "apiServer": {
    "host": "",
    "port": 6543,
    "authTokenSecret": "<generate: openssl rand -hex 32>",
    "defaultSecurityHeaders": true,
    "tlsEnable": false
  },
  "zipReport": {
    "concurrency": 8,
    "baseHttpPort": 22000
  },
  "log": {
    "level": "info"
  }
}
```

Then run with your configuration. The mounted directory replaces the image's bundled `/app/config`, so it must contain
`config.json`:

```shell
# Mount your configuration directory
docker run -p 6543:6543 \
  -v $(pwd)/config:/app/config \
  zipreport-server:3.1.1
```

## With TLS/HTTPS

Generate certificates (or use your own):

```shell
cd config
./generate_certs.sh
cd ..
```

The container runs as the unprivileged `zipreport` user, which cannot read a key that is only readable by your host
user (`generate_certs.sh` creates it with mode 0600). Give that user ownership of the key:

```shell
sudo chown "$(docker run --rm --entrypoint id zipreport-server:3.1.1 -u)" config/ssl/server.key
```

Update `config.json` to enable TLS:

```json
{
  "apiServer": {
    "tlsEnable": true,
    "tlsCert": "config/ssl/server.crt",
    "tlsKey": "config/ssl/server.key",
    "authTokenSecret": "<generate: openssl rand -hex 32>"
  }
}
```

Run with TLS:

```shell
docker run -p 6543:6543 \
  -v $(pwd)/config:/app/config \
  zipreport-server:3.1.1
```

Clients then use `https://`; with the self-signed certificate, curl needs `-k` (or `--cacert` with a certificate whose
name matches the host):

```shell
curl -k -X POST https://localhost:6543/v2/render \
  -H "X-Auth-Key: $ZIPREPORT_API_KEY" \
  -F "report=@report.zpt" -F "page_size=A4" -F "margins=standard" \
  -o output.pdf
```

## Using Prebuilt Image

```shell
# Pull the latest release
docker pull ghcr.io/zipreport/zipreport-server:latest

# Or specific version
docker pull ghcr.io/zipreport/zipreport-server:3.1.1

# With zchromium instead of Chrome (amd64 only), see below
docker pull ghcr.io/zipreport/zipreport-server:latest-zchromium

# Run with mounted configuration
docker run -p 6543:6543 \
  -v $(pwd)/config:/app/config \
  ghcr.io/zipreport/zipreport-server:3.1.1
```

## Image with zchromium

[zchromium](https://github.com/zipreport/zchromium) is a Chromium with more of CSS paged media: footnotes, running
headers, page references and leaders without paged.js. Its
[template guide](https://github.com/zipreport/zchromium/blob/main/AGENTS.md) shows how to write each of them. Clients
should send `css_page_size=true`, so that the page sizes of the document count. Linux x86-64 only.

Every release after 3.1.1 has an image with it, under the tags of the normal image with `-zchromium` added:

```shell
docker run -p 6543:6543 -e ZIPREPORT_API_KEY ghcr.io/zipreport/zipreport-server:latest-zchromium
```

Without Docker, unpack the archive of a [zchromium release](https://github.com/zipreport/zchromium/releases) and name the
binary in `zipReport.browserPath` or `ZIPREPORT_BROWSER`:

```shell
ZIPREPORT_BROWSER=/opt/zchromium/headless_shell ./bin/zipreport-server -c config/config.json
```

To build it yourself, see [Development](development.md#building-the-zchromium-image).

## Docker Compose Example

```yaml
services:
  zipreport:
    image: ghcr.io/zipreport/zipreport-server:3.1.1
    ports:
      - "6543:6543"
      # Metrics: the mounted config.json must enable metrics and set prometheus.host to "0.0.0.0"
      - "2220:2220"  # Prometheus metrics (if enabled)
    volumes:
      - ./config:/app/config
    restart: unless-stopped
```

## Configuration Options

See [Configuration](configuration.md) for complete configuration reference with 60+ options including:
- API server settings (host, port, timeouts, TLS)
- Authentication configuration
- Prometheus metrics endpoint
- ZipReport rendering engine settings
- Logging configuration with rotation
