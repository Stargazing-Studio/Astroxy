# ProxyPool

A Go proxy-pool: periodically fetches free proxies, tests them by country and
speed, groups them, and generates Clash subscriptions. Ships a Next.js + shadcn
admin UI embedded in a single Go binary.

## Quick start (Windows / PowerShell)

```powershell
.\start.ps1                 # build + run with configs\config.yaml
```

First run defaults to the `admin` password (`config.auth.password`). Open
`http://127.0.0.1:8080/` and sign in.

Other options:

```powershell
.\start.ps1 -BuildOnly              # just build, don't run
.\start.ps1 -NoBuild                # run the existing bin\proxypool.exe
.\start.ps1 -Config my.local.yaml   # use a different config
```

## Quick start (macOS / Linux / Git Bash)

```bash
./start.sh                 # build + run with configs/config.yaml
./start.sh --build-only     # just build
./start.sh --no-build       # run the existing bin/proxypool
```

## What the build does

`build.ps1` / `build.sh` performs three steps:

1. **Frontend** — `cd web && npm ci && npm run build` (Next.js static export to
   `web/out/`, 12 pages).
2. **Embed** — mirror `web/out/` into `internal/web/dist/` so Go's
   `//go:embed all:dist` (selected by the `dist` build tag) bakes the SPA into
   the binary.
3. **Binary** — `go build -tags dist -o bin/proxypool ./cmd/proxypool`.

Pass `-SkipWeb` / `--skip-web` to reuse an existing `web/out` and only re-run
the Go build (fast iteration on backend changes).

> `go build ./...` (without `-tags dist`) still works — it uses a placeholder
> handler — but the embedded SPA requires the `dist` tag and a populated
> `internal/web/dist/`.

## Configuration

`configs/config.yaml` is the default. Notable sections:

| Section          | Purpose                                         |
|------------------|-------------------------------------------------|
| `sources`        | upstream free-proxy / subscription feeds        |
| `checker`        | concurrency, timeout, speedtest URL             |
| `scheduler`      | fetch / check intervals                          |
| `store.path`     | bbolt db path (`data/proxypool.db`)              |
| `api.addr`       | HTTP listen address (`127.0.0.1:8080`)          |
| `auth.password`  | login password (defaults to `admin`)            |
| `entry`          | HTTP CONNECT + SOCKS5 listener ports (0 = off)  |

## Auth & WebSocket

Protected `/api/*` routes accept the token via `Authorization: Bearer`, a
`session` cookie, or a `?token=` query parameter (used by the browser
WebSocket, which can't set headers). Login: `POST /api/auth/login`.

## Tests

```powershell
go test ./...            # 16 backend packages
cd web; npx vitest run   # 10 frontend tests
cd web; npm run build    # static export must succeed
```

`make test` / `make web` / `make run` are also available where `make` exists.
