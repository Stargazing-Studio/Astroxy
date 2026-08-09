# Astroxy — Frontend↔Backend API Contract (v2)

This is the binding contract between the Next.js frontend (`web/`, Astroxy UI) and the Go backend. Both backend and frontend agents MUST follow it exactly. JSON field names are camelCase and must match.

Base URL: same origin (frontend served by backend at `/`). API under `/api`. WebSocket at `/api/ws`.

Auth: `POST /api/auth/login` sets a session. The frontend stores a session token in localStorage (`ep_session`). Protected `/api/*` endpoints (except `/api/auth/*` and `/api/sub*` and `/api/health`) require a valid session — accept the token via `Authorization: Bearer <token>` header OR a `session` cookie. If missing/invalid → 401. The frontend's auth-context is purely client-side session bookkeeping; the backend must validate the token on every protected call. Default password comes from config (`auth.password`), default `admin`. On success return `{ token, expires_at }`.

All list endpoints support pagination where the UI paginates: `?page=1&size=25`. Response shape for paginated lists: `{ items: [], total: number }`. Non-paginated lists return bare arrays.

---

## 1. Auth
- `POST /api/auth/login`
  - body: `{ password: string, remember: boolean }`
  - 200: `{ token: string, expires_at: string(ISO) }` ; 401: `{ error: string }`
- `POST /api/auth/logout` — protected; 200 `{ ok: true }`
- `GET /api/auth/session` — protected; 200 `{ authenticated: true, expires_at: string }` (for rehydration/validation)

## 2. Dashboard / Stats
- `GET /api/stats` →
  ```json
  {
    "totalNodes": number,
    "healthyNodes": number,
    "pendingNodes": number,
    "unavailableNodes": number,
    "blacklistedNodes": number,
    "disabledNodes": number,
    "currentUploadSpeed": number,   // bytes/sec, 0 if entry listener disabled
    "currentDownloadSpeed": number,
    "totalUpload": number,           // cumulative bytes
    "totalDownload": number,
    "byStatus": { "healthy": N, "pending": N, "unavailable": N, "blacklisted": N, "disabled": N },
    "byProtocol": { "HTTP": N, "HTTPS": N, "SOCKS5": N, "SS": N, "VMess": N, "Trojan": N },
    "byRegion": { "Asia Pacific": N, "Europe": N, "North America": N, "Oceania": N, "Other": N },
    "byCountry": { "US": N, "JP": N, ... },
    "byTier": { "ultrafast": N, "fast": N, "medium": N, "slow": N, "auto": N }
  }
  ```

## 3. Nodes (proxy nodes)
Node JSON (single object shape used everywhere):
```json
{
  "id": "string",
  "name": "string",
  "protocol": "HTTP|HTTPS|SOCKS5|SS|VMess|Trojan",
  "host": "string",
  "port": number,
  "region": "string",
  "country": "string",
  "countryCode": "string",
  "status": "healthy|pending|unavailable|blacklisted|disabled",
  "latency": number,            // ms, 0 if unknown
  "activeConnections": number,  // live, 0 if listener disabled
  "successCount": number,       // probe survival (checker/scheduler probe path)
  "failureCount": number,       // probe failures
  "forwardSuccessCount": number, // real forward successes (entry listener, in-memory)
  "forwardFailureCount": number, // real forward failures (entry listener, in-memory)
  "source": "string",
  "latestError": "string|null",
  "uploadTotal": number,        // bytes
  "downloadTotal": number,      // bytes
  "lastSuccessAt": "ISO|null",
  "lastFailureAt": "ISO|null",
  "createdAt": "ISO",
  "speedTier": "ultrafast|fast|medium|slow|auto",
  "anonymity": "transparent|anonymous|elite|unknown",
  "raw": "string"               // original uri/config if from subscription
}
```
- `GET /api/nodes?search=&protocol=&region=&country=&status=&tier=&sort=&dir=&page=&size=` → `{ items: Node[], total }`
  - status values: `healthy|pending|unavailable|blacklisted|disabled` (or omit for all)
  - sort: `name|status|latency|successRate|country` ; dir: `asc|desc`
- `GET /api/nodes/:id` → Node | 404
- `POST /api/nodes` — add a manual node. body: `{ name, protocol, host, port, ...optional }` → Node (201)
- `PUT /api/nodes/:id` — update node (manual nodes). body: partial Node → Node
- `DELETE /api/nodes/:id` → 204
- `POST /api/nodes/:id/probe` → `{ latency, healthy, error }` (single-node health probe)
- `POST /api/nodes/:id/blacklist` → Node (status=blacklisted)
- `POST /api/nodes/:id/enable` → Node (status=healthy/disabled toggle → healthy)
- `POST /api/nodes/:id/disable` → Node (status=disabled)
- Bulk: `POST /api/nodes/bulk` body: `{ ids: string[], action: "probe"|"blacklist"|"enable"|"disable"|"remove" }` → `{ affected: number }`
- `GET /api/nodes/regions` → `["Asia Pacific","Europe","North America","Oceania","Other"]`

## 4. Sources
Source JSON:
```json
{
  "id": "string",
  "name": "string",
  "url": "string",
  "type": "subscription|manual|list|geonode|clash|base64",
  "format": "auto|base64|clash|json|raw|csv",
  "status": "active|error|refreshing",
  "enabled": boolean,
  "refreshInterval": "string (e.g. 6h)",
  "lastRefresh": "ISO|null",
  "nextRefresh": "ISO|null",
  "nodeCount": number,
  "quality": "excellent|good|fair|poor",
  "lastError": "string|null"
}
```
- `GET /api/sources` → Source[]
- `POST /api/sources` body: `{ name, url, format, refreshInterval, enabled }` → Source (201)
- `PUT /api/sources/:id` → Source
- `DELETE /api/sources/:id` → 204
- `POST /api/sources/:id/refresh` → `{ job_id }` (async refresh)
- `POST /api/sources/refresh-all` → `{ job_id }`

## 5. Import (paste content)
- `POST /api/import/parse` body: `{ content: string, format?: "auto"|"raw"|"base64"|"clash"|"json"|"csv" }` →
  `{ detectedFormat, valid, invalid, duplicate, errors: [{line, content, reason}] }` (dry-run, no save)
- `POST /api/import` body: `{ content, format? }` → `{ imported, valid, invalid, duplicate }` (saves parsed nodes as manual source)

## 6. Health Check / Diagnostics jobs
- `POST /api/check` → `{ job_id }` (already-running returns same id)
- `GET /api/check/active` → `{ job_id, done, total, healthy, unhealthy }` | `{}` if none
- WebSocket `/api/ws` streams JSON events:
  - `{ type: "check.progress", done, total, healthy, unhealthy, job_id }`
  - `{ type: "check.done", done, total, healthy, unhealthy, job_id, duration_ms }`
  - `{ type: "fetch.done", source, count, job_id, err? }`
  - `{ type: "log", level: "info|warn|error", message, timestamp }`
  - `{ type: "traffic", upload, download, ts }` (periodic, 0s if listener disabled)
  - `{ type: "node.event", nodeId, nodeName, status, message, timestamp }`

## 7. Diagnostics / Events / Logs
- `GET /api/events?limit=50` → HealthEvent[]
  ```json
  { "id":"string","nodeId":"string","nodeName":"string","type":"healthy|unhealthy|recovered|blacklisted","timestamp":"ISO","message":"string" }
  ```
- `GET /api/logs?limit=100&level=&search=` → `{ items: [{id, time, level, message}], total }` (event log; level filter all/info/warn/error). Backend keeps a ring buffer (e.g. last 1000 entries).
- `GET /api/traffic?hours=24` → `[{ timestamp, upload, download }]` (per-hour buckets; 0s if listener disabled — synthesize zeros so chart renders)
- `GET /api/diagnostics/problematic?limit=5` → Node[] sorted by failure rate
- `GET /api/diagnostics/top-traffic?limit=5` → Node[] sorted by downloadTotal
- `GET /api/diagnostics/error-distribution` → `[{ type, count }]` (aggregated from latestError categories: "Connection Timeout", "Connection Refused", "SSL Error", "DNS Resolution", "Other")
- `GET /api/diagnostics/latency-distribution` → `[{ range, count }]` (bands: 0-50,50-100,100-150,150-200,200+)
- `POST /api/diagnostics/reconnect` → `{ ok: true }` (no-op marker; used by UI)

## 8. Config / Settings
Settings JSON (the whole settings page saves this object):
```json
{
  "systemName": "string",
  "logLevel": "debug|info|warn|error",
  "enableMetrics": boolean,
  "httpPort": number,
  "socksPort": number,
  "bindAddress": "string",
  "allowLan": boolean,
  "enableMultiPort": boolean,
  "portRangeStart": number,
  "portRangeEnd": number,
  "strategy": "round-robin|random|least-latency|least-connections|weighted",
  "maxRetries": number,
  "retryDelay": number,          // ms
  "healthCheckInterval": number, // seconds
  "healthCheckTimeout": number,  // seconds
  "unhealthyThreshold": number,
  "autoBlacklist": boolean,
  "autoRefresh": boolean,
  "refreshInterval": number,     // hours
  "refreshOnStartup": boolean,
  "enableGeoIP": boolean,
  "geoIPDatabase": "maxmind|ipinfo|ip2location",
  "preferredRegions": "string"
}
```
- `GET /api/config` → Settings (plus an `auth.password` is NEVER returned; use a `hasPassword: true` marker)
- `PUT /api/config` body: Settings → `{ ok: true, requiresReload: boolean }` (persist to config file; applies live where possible, marks needsReload for listener/port changes)
- `POST /api/config/reload` → `{ ok: true }` (restart listeners/scheduler with new config)

## 9. Subscriptions / Clash (backend extra → frontend adds pages)
The backend already generates Clash YAML by country×tier. The frontend will ADD two pages (Subscriptions, Groups) in the same shadcn style.
- `GET /api/groups` → `[{ country, countryCode, tier, count }]` (country×tier matrix) plus `[{ region, count, healthy }]` for regional. Use: `GET /api/groups?by=country|tier|region`.
- `GET /api/sub?format=clash|plain&group=&country=&tier=&alive=true` → Clash YAML (text/plain) or plain uri list (text/plain)
- `GET /api/sub/meta` → `{ clashUrl, plainUrl, groups: [{name, type, count}] }` (for the Subscriptions page to show copy/download links and group preview)

## 10. System
- `GET /api/health` → `{ ok: true, version, uptime_s, listener: { http: bool, socks: bool } }` (unauth)
- `GET /api/version` → `{ version, build, goVersion }` (unauth)

---

## Backend implementation guidance
- Reuse existing packages: model, config, source, geo, store, checker, clash, scheduler. EXTEND them; do not rewrite from scratch unless needed.
- Add `internal/auth/` (session token store, compare password from config, issue opaque token, expiry). Token store in-memory + optional persistence.
- Add `internal/eventbus/` (pub/sub for log/traffic/node.event/check.progress → WS fanout). The scheduler/checker publish; the api WS subscribes.
- Add `internal/entry/` (HTTP CONNECT + SOCKS5 listener) for full implementation: listen on httpPort/socksPort, pick a healthy node via strategy, forward, count traffic + successes/failures, auto-blacklist on threshold. Provide a "disabled" mode when ports are 0. Keep it behind an interface so tests stub it.
- Add `internal/metrics/` (in-memory counters: per-node upload/download/success/failure, current speed EWMA, traffic time-series ring buffer).
- Add `internal/logbuf/` (ring buffer of recent log entries for /api/logs).
- Add region mapping: country code → region (Asia Pacific/Europe/North America/Oceania/Other). Small table in geo package.
- Persist sources as first-class: store sources config + runtime state (lastRefresh, nodeCount, quality, lastError) in bbolt or a json sidecar so CRUD survives restart.
- Status mapping: model.Proxy.Alive + checks → healthy/pending/unavailable/blacklisted/disabled. Add a `Status` field to model.Proxy (derive + store explicit for blacklist/disabled).

## Frontend implementation guidance
- Create `lib/api.ts` with typed fetch wrappers for every endpoint above, using the same `fetch` + bearer token (read from localStorage `ep_session.token`). 401 → redirect to `/session-expired`.
- Replace ALL `mock-data`/`setTimeout` usages with real API calls + loading states. Keep mock-data ONLY for type definitions (move types to `lib/types.ts`).
- Add pages: `/subscriptions` (Clash sub management) and `/groups` (country×tier matrix), matching the existing visual language (rounded-2xl cards, status colors, shadcn). Add nav entries in app-sidebar.
- Configure `next.config.mjs` with `output: 'export'` and `images.unoptimized: true` for static SPA export consumable by Go embed. Ensure client-only auth works under static export (no SSR). Handle basePath if needed.
- Keep next-themes dark/light, globals.css tokens, all animations.

## Tests
- Backend: extend tests for new packages (auth, eventbus, entry stub, metrics, logbuf, region map, status derivation, import parser, sources CRUD). Integration test the full API with httptest + mem store. Keep ≥80% coverage on new code.
- Frontend: add Vitest (install as devDep) tests for `lib/api.ts` (mock fetch) and key helpers. `npm run build` (static export) must succeed.
