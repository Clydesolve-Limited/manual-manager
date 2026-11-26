<p align="center">
  <img src=".github/logo.png" alt="manual-manager" width="256">
</p>

<h1 align="center">manual-manager</h1>

<p align="center">
  <b>Every downloaded manual in one place, with an in-browser preview.</b>
</p>

<!--
  Badges resolve against github.com/Clydesolve-Limited/manual-manager. The licence and
  release badges come from shields.io; the CI badge comes from this repository's own
  build.yml workflow; the GHCR badge is a static shields.io badge whose text carries
  the <version> placeholder for the published container image. All of them activate at
  first publish, once the public repository, the workflow file and the first v* tag
  exist.
-->
<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/github/license/Clydesolve-Limited/manual-manager" alt="MIT licence"></a>
  <a href="https://github.com/Clydesolve-Limited/manual-manager/releases/latest"><img src="https://img.shields.io/github/v/release/Clydesolve-Limited/manual-manager" alt="latest release"></a>
  <a href="https://github.com/Clydesolve-Limited/manual-manager/actions/workflows/build.yml"><img src="https://github.com/Clydesolve-Limited/manual-manager/actions/workflows/build.yml/badge.svg" alt="CI status"></a>
  <a href="https://github.com/Clydesolve-Limited/pkgs/container/manual-manager"><img src="https://img.shields.io/badge/docker%20pull-ghcr.io%2Fclydesolve--limited%2Fmanual--manager%3A%3Cversion%3E-blue?logo=docker" alt="GHCR container image manual-manager"></a>
</p>

## Introduction

`manual-manager` is a small self-hosted web application that keeps all your downloaded
product manuals together in one easily accessible space. Upload a PDF or HTML manual with a
name, and it is stored, listed, previewed in the browser and downloadable from a single page.
It is written in Go with the [chi](https://github.com/go-chi/chi) router and an embedded
SQLite database (modernc.org/sqlite, pure Go, no CGO), so the whole application runs as one
binary or one container with no external services. It was created by
<a href="https://www.clydesolve.com">ClydeSolve Limited</a>.

## Features

- Upload manuals as PDF or HTML: `.pdf`, `.html` and `.htm` are accepted (checked
  server-side, case-insensitively). The form asks for a name and a file, nothing else.
- In-browser preview panel: the manual list sits beside a preview pane; PDFs render natively
  and HTML manuals display with a `Content-Security-Policy: sandbox` header that blocks all
  script execution.
- Gzip storage: uploads are compressed once to `uploads/` as
  `{id}_{timestamp}_{slug}.{ext}.gz` and decompressed on the fly when served.
- JSON API under `/api/manuals` for listing, creating, fetching, updating and deleting
  manuals.
- Download the original file as an attachment, rename a manual, replace its file, or delete
  the record together with its stored file.
- SQLite database in WAL mode, created automatically on first start.
- Security hardening: a 51 MB request-body cap (oversized uploads are rejected with `413`),
  a same-origin check on state-changing requests (CSRF mitigation), a path-traversal guard
  on stored filenames, a content-type allowlist for inline preview, security headers on
  every response, request timeouts with graceful shutdown, and a non-root container image.

## Install

### Docker (recommended)

```sh
docker pull ghcr.io/clydesolve-limited/manual-manager:latest
```

Run it with Docker Compose:

```yaml
services:
  app:
    image: ghcr.io/clydesolve-limited/manual-manager:latest
    restart: unless-stopped
    ports:
      - "6080:8080"
    environment:
      PORT: "8080"
    volumes:
      - manual_uploads:/app/uploads
      - manual_db:/app/data

volumes:
  manual_uploads:
  manual_db:
```

```sh
docker compose up -d
```

Then browse to `http://127.0.0.1:6080/`. The image runs as a non-root user and keeps the
database in `/app/data` and the manuals in `/app/uploads`; the two named volumes preserve
both across upgrades. Pin a specific release with
`ghcr.io/clydesolve-limited/manual-manager:v<version>` instead of `:latest`. Note that the
compose port mapping above publishes on all network interfaces: see Security before exposing
this service to a network.

The image is published to GHCR by CI: every push to the public repository pushes an image
tagged with the branch name, and each release (a `v*` tag) additionally updates `:latest`
and creates the GitHub Release. The repository's own [docker-compose.yml](docker-compose.yml)
builds the image from source instead (`make run`) and adds memory and CPU limits, a
healthcheck and log rotation.

### From source

```sh
git clone https://github.com/Clydesolve-Limited/manual-manager.git
cd manual-manager
make dev
```

`make dev` runs `go run .`; running `go run .` directly is equivalent. `make help` lists
every target, including the gate suite `make verify lint vulncheck test`.

## Usage

### Web interface

1. **Browse**: open `http://127.0.0.1:8080/` (or `http://127.0.0.1:6080/` under compose).
   The home page lists every manual with its name, file type, size and dates.
2. **Upload**: open `/manuals/new`, enter a name, choose a PDF or HTML file and submit; the
   application redirects back to the list.
3. **Preview**: select a manual to open the side preview panel. The file is served inline
   from `/manuals/{id}/view`; HTML previews render with scripts blocked.
4. **Edit**: `/manuals/{id}/edit` renames the manual and optionally replaces its file.
5. **Download**: `/manuals/{id}/raw` sends the original file as an attachment.
6. **Delete**: removes the record and its stored file.

### JSON API

| Method | Path | Result |
| --- | --- | --- |
| `GET` | `/api/manuals` | `200`, array of manuals (`[]` when empty) |
| `POST` | `/api/manuals` | `201`, the created manual |
| `GET` | `/api/manuals/{id}` | `200`, one manual; `404` with `{"error": "Manual not found"}` |
| `PUT` | `/api/manuals/{id}` | `200`, the updated manual |
| `DELETE` | `/api/manuals/{id}` | `204`, empty body |

Create and update take `multipart/form-data` (the `name` field is required, `manual_file` is
required on create and optional on update), not a JSON body. Every response is JSON:

```sh
# List every manual
curl http://127.0.0.1:8080/api/manuals

# Create one (manual_file must be a PDF or HTML file)
curl -F "name=Camera User Manual" -F "manual_file=@camera.pdf" http://127.0.0.1:8080/api/manuals

# Fetch one
curl http://127.0.0.1:8080/api/manuals/1

# Rename it (multipart PUT)
curl -X PUT -F "name=Camera Manual" http://127.0.0.1:8080/api/manuals/1

# Delete it
curl -X DELETE http://127.0.0.1:8080/api/manuals/1
```

A manual serialises as:

```json
{
  "id": 1,
  "name": "Camera User Manual",
  "filename": "1_20261126101503_camera-user-manual.pdf.gz",
  "content_type": "application/pdf",
  "size": 1048576,
  "created_at": "2026-11-26T10:15:03Z",
  "updated_at": "2026-11-26T10:15:03Z"
}
```

Validation failures return `400` with `{"error": "..."}`, oversized requests `413`, and
missing manuals `404`.

## Configuration

| Setting | Default | Description |
| --- | --- | --- |
| `-db` | `manuals.db` | Path to the SQLite database file. |
| `-port` | `8080` | Server port. |
| `-addr` | `127.0.0.1` | Listen address. Use `0.0.0.0` to accept connections from other hosts. |
| `-version` | off | Print the build version (`manual-manager <version>`) and exit. An unstamped build reports `dev`. |
| `PORT` (environment variable) | unset | When set, overrides `-port`. The container image sets `PORT=8080`. |

Example:

```sh
go run . -db data/manuals.db -addr 127.0.0.1 -port 8080
```

The container image starts with `-db data/manuals.db -addr 0.0.0.0` and `PORT=8080`; the
compose file maps host port `6080` to it.

## Requirements

- **Go 1.26.0 or later**, only to build from source. `go.mod` pins
  `toolchain go1.26.11`, which the default `GOTOOLCHAIN=auto` setting downloads
  automatically; CI pins the same version.
- **Docker with Compose**, only for the container deployment. The image itself has no Go
  toolchain requirement.
- No CGO and no external services: SQLite is embedded through modernc.org/sqlite.
- For the full gate suite: `staticcheck`, `golangci-lint` and `govulncheck`. The Makefile
  resolves them from the Go bin directory, `~/.local/bin` then `PATH`, and prints the install
  command when one is missing.

## Security

**This application has no authentication.** Every route, web interface and JSON API alike,
is open to anyone who can reach the port. There is no login, no token and no access control:
whoever can connect has full read, write and delete over every stored manual.

- The server binds to `127.0.0.1` by default, so only processes on the same machine can
  connect. Exposing it deliberately (`-addr 0.0.0.0`, or the compose port mapping, which
  publishes on all interfaces) hands full control of the data to anyone with network access.
  For host-local access only, publish `127.0.0.1:6080:8080`; otherwise put the service
  behind a reverse proxy with authentication, a VPN, or a firewall rule.
- Hardening that is in place mitigates abuse by clients that already have access. It is not
  access control:
  - Uploads are capped at a 51 MB request body and rejected with `413` before any record is
    created.
  - HTML previews are served with `Content-Security-Policy: sandbox`, which blocks all
    script execution, so stored HTML cannot run script in the application's origin.
  - `POST`, `PUT` and `DELETE` requests are rejected with `403` when their `Origin` header
    does not match the request host, which blocks cross-site form posts (CSRF mitigation).
  - Stored filenames must be local paths (checked with `filepath.IsLocal`) before any
    filesystem call, so a poisoned database row cannot escape `uploads/`.
  - Inline preview only serves `application/pdf` and `text/html`; every response carries
    `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`
    (never `no-referrer`, which nulls the serialized `Origin` on POST and would make the
    CSRF check above reject legitimate uploads) and a
    `frame-ancestors 'self'` policy.
  - All SQL uses parameterised queries; handlers run under a 60 second timeout with 10
    second read and write timeouts and graceful shutdown; the container runs as a non-root
    user (uid 10001).

## Related projects

- `job-lister`: the sibling application this project was modelled on. It shares the same
  chi router, HTML template and gzip-upload architecture, with SQLite replacing PostgreSQL
  and a single file per manual replacing job-lister's attachment model.

## License

`manual-manager` is released under the MIT licence. See [LICENSE](LICENSE) for the full
text.
