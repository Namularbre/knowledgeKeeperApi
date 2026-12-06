# knowledgeKeeperApi

Personal knowledge-keeper REST API written in Go. Authentication and document metadata are backed by MariaDB; document files are stored in S3-compatible Garage. OpenAPI/Swagger UI is bundled in the binary.

---

## Requirements

| Tool | Version | Why |
|---|---|---|
| Go | 1.25.3 | Build the API |
| Docker + Compose | recent | Run MariaDB (and optionally the API) locally |
| swag CLI | v1.16.3 | Regenerate the OpenAPI spec from annotations (only needed when annotations change) |

Install `swag` once:

```sh
go install github.com/swaggo/swag/cmd/swag@v1.16.3
```

Make sure `$(go env GOPATH)/bin` is on your `PATH` (typically `~/go/bin`):

```sh
echo 'export PATH="$PATH:$(go env GOPATH)/bin"' >> ~/.zshrc
source ~/.zshrc
```

---

## Configuration

The API looks for `.env` in the current working directory (use the project root when running from an IDE). Values in `.env` take priority; settings absent from the file fall back to OS environment variables. If the file is missing, all settings come from the OS environment. An explicitly empty value in `.env` stays empty. Invalid or unreadable files produce a configuration error.

| Variable | Required | Default | Notes |
|---|---|---|---|
| `PORT` | no | `8080` | HTTP listen port |
| `DB_HOST` | yes | — | MariaDB host |
| `DB_PORT` | yes | — | MariaDB port |
| `DB_NAME` | yes | — | Database name |
| `DB_USER` | yes | — | App DB user |
| `DB_PASSWORD` | no | — | App DB password |
| `JWT_SECRET` | yes | — | HS256 signing secret. Use a long random string. |
| `JWT_ISSUER` | no | `knowledgeKeeperApi` | `iss` claim |
| `JWT_TTL` | no | `15m` | Access-token lifetime (Go duration: `15m`, `1h`, …) |
| `JWT_REFRESH_TTL` | no | `168h` | Refresh-token lifetime (7 days) |
| `S3_ENDPOINT` | yes | — | S3-compatible endpoint; Compose uses Garage at `http://garage:3900` |
| `S3_REGION` | yes | — | S3 signing region; Compose uses `garage` |
| `S3_BUCKET` | yes | — | Existing bucket to use for documents |
| `S3_ACCESS_KEY` | yes | — | S3/Garage access key |
| `S3_SECRET_KEY` | yes | — | S3/Garage secret key |
| `DOCUMENT_MAX_SIZE_BYTES` | no | `10485760` | Per-file upload limit; maximum `1073741824` |
| `MARIADB_ROOT_PASSWORD` | yes (compose) | — | Used by the MariaDB container only |

Generate a strong `JWT_SECRET`:

```sh
openssl rand -base64 48
```

---

## Run

### Option A — full stack with Docker Compose (recommended)

```sh
docker compose up --build
```

This starts MariaDB, Garage, and the API. On first boot the API applies its embedded database schemas, including the auth and documents tables.

API: <http://localhost:8080>
Swagger UI: <http://localhost:8080/swagger/index.html>

Stop everything (keeps DB volume):

```sh
docker compose down
```

Stop and wipe the DB volume:

```sh
docker compose down -v
```

### Option B — local Go, Dockerized DB

```sh
docker compose up -d db
go run ./cmd/api
```

For a local Go run, set `DB_HOST=127.0.0.1` in `.env`. Use `DB_HOST=db` when running the API in Docker Compose. If `.env` is absent, set the required variables in your shell or IDE instead.

### Option C — go run, no Docker

Bring your own MariaDB, then:

```sh
go run ./cmd/api
```

---

## Endpoints

| Method | Path | Auth | Purpose |
|---|---|---|---|
| `GET` | `/version` | none | Build version (CI-friendly) |
| `GET` | `/health` | none | Liveness probe |
| `POST` | `/auth/register` | none | Create a user |
| `POST` | `/auth/login` | none | Exchange credentials for tokens |
| `POST` | `/auth/refresh` | none | Rotate the token pair |
| `POST` | `/documents` | bearer | Upload a PDF, DOCX, or UTF-8 text document |
| `GET` | `/documents` | bearer | List documents owned by the authenticated user |
| `GET` | `/documents/{id}/download` | bearer | Download an owned document |
| `DELETE` | `/documents/{id}` | bearer | Delete an owned document and its stored object |
| `GET` | `/swagger/*` | none | Swagger UI + raw spec |

Quick smoke test:

```sh
curl -X POST localhost:8080/auth/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"alice@example.com","password":"hunter22"}'

curl -X POST localhost:8080/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"email":"alice@example.com","password":"hunter22"}'
```

---

## OpenAPI / Swagger

The spec is generated from godoc-style annotations on the handlers (`swaggo/swag`). Annotations are the source of truth; the `docs/` folder is generated and committed.

Regenerate after editing any annotation or adding a route:

```sh
./scripts/swag.sh
```

This produces `docs/docs.go`, `docs/swagger.json`, `docs/swagger.yaml`.

The Swagger UI is served by the binary itself at `/swagger/index.html` — no external files at runtime.

GitHub Actions also regenerates the specification on every push and pull request,
checks that the committed files are current, and publishes the JSON and YAML files
as the `openapi-specification` workflow artifact.

### Where annotations live

- General API metadata (title, version, security scheme): `cmd/api/main.go`
- Per-route annotations: `internal/auth/infra/http/handlers.go`, `internal/documents/infra/http/handlers.go`, `internal/infra/http/server.go`
- DTOs referenced by `@Param` / `@Success` / `@Failure`: exported types in those same files

Bearer auth is declared globally (`@securityDefinitions.apikey BearerAuth`); apply it to a route by adding `// @Security BearerAuth` to the handler godoc once you start protecting endpoints.

---

## Version stamping (CI/CD)

The default version comes from [`VERSION`](./VERSION) and is exposed in code via `internal/version.Version`. Override at build time:

```sh
VERSION=$(cat VERSION)
go build -ldflags "-X github.com/Namularbre/knowledgeKeeperApi/internal/version.Version=${VERSION}" ./cmd/api
```

`/version` returns the stamped value, so CI/CD can tag images and verify a deployment matches the released version.

---

## Project layout

```
cmd/api/                 Composition root + swagger general annotations
internal/
  config/                Env loading
  version/               Build-stamped version variable
  infra/
    db/                  MariaDB connector + schema applier
    http/                Base HTTP server (meta routes, swagger mount, route registrar)
  auth/                  Auth bounded context (hexagonal)
    domain/              Entities, errors, ports (zero infra deps)
    app/                 Use cases (register, login, refresh)
    infra/               Adapters: bcrypt, JWT, MySQL repos, HTTP handlers
      sql/               Embedded bootstrap schema
  documents/             Document upload, listing, download, and deletion
    domain/              Document model and repository/storage ports
    app/                 Document use cases and file validation
    infra/               HTTP, MySQL, and S3-compatible Garage adapters
docs/                    Generated OpenAPI artifacts (do not edit by hand)
scripts/swag.sh          Regenerate OpenAPI spec
```

---

## Common tasks

| Task | Command |
|---|---|
| Run full stack | `docker compose up --build` |
| Stop stack | `docker compose down` |
| Wipe DB | `docker compose down -v` |
| Run API only (against compose DB) | Set `DB_HOST=127.0.0.1` in `.env`, then `docker compose up -d db && go run ./cmd/api` |
| Regenerate OpenAPI | `./scripts/swag.sh` |
| Build production binary | `go build -ldflags "-s -w -X github.com/Namularbre/knowledgeKeeperApi/internal/version.Version=$(cat VERSION)" -o bin/api ./cmd/api` |
| Tidy dependencies | `go mod tidy` |

### Document storage

Compose provides the S3-compatible Garage service and configures the API to use path-style requests. Uploads are stored in the configured bucket; the API records document metadata and an opaque storage key in MariaDB. Document keys are never returned by the API. Only the owner can list, download, or delete their documents; sharing is not enabled yet.

Upload a PDF, DOCX, or UTF-8 plain text file with a bearer access token. The multipart field names are `file`, `name`, and optional `description`:

```sh
curl -X POST http://localhost:8080/documents -H "Authorization: Bearer $TOKEN" -F "file=@notes.txt" -F "name=Notes" -F "description=Example"
curl http://localhost:8080/documents -H "Authorization: Bearer $TOKEN"
curl -OJ http://localhost:8080/documents/1/download -H "Authorization: Bearer $TOKEN"
curl -X DELETE http://localhost:8080/documents/1 -H "Authorization: Bearer $TOKEN"
```

The upload response contains its ID and metadata, but not the storage key. Downloads and deletion return `404` for both missing documents and documents owned by someone else.
