import type { ProxySession, FeedbackReceipt, ManagedClient, ClientPolicy, ClientUsage } from './types'
// Typed fetch client for the Astroxy backend (docs/API_CONTRACT.md v2).
//
// Base URL: same origin `/api`, overridable via `NEXT_PUBLIC_API_BASE`.
// Auth: bearer token read from localStorage `ep_session.token`.
// On 401 the session is cleared and the user is redirected to `/session-expired`.

import {
	ProbeAgent,
	ProbeResult,
	ProbeRun,
	ProbeMatrix,
	ProbeCoverage,
  ProbeSettings,
  ProbeDeployment,
  ActiveCheck,
  CheckCoverage,
  CheckJobStatus,
  APIKeyConfig,
  CountryTierGroup,
  DashboardStats,
  DistributeParams,
  DistributeRefreshResult,
  DistributeResult,
  DistributeStats,
  Enable2FAConfirmResponse,
  Enable2FASecretResponse,
  ErrorDistribution,
  HealthEvent,
  ImportParseResult,
  ImportResult,
  LatencyDistribution,
  LogEntry,
  ManagedUser,
  NodeStatus,
  Paginated,
  ProxyNode,
  RegionGroup,
  Settings,
  Source,
  SubMeta,
  SystemHealth,
  TrafficData,
  LoginResponse,
  UserRole,
  VersionInfo,
  WSCheckDone,
  WSCheckProgress,
  WSLogEvent,
  WSNodeEvent,
  WSFetchDone,
  WSFetchError,
  WSFetchStart,
  WSTrafficEvent,
} from '@/lib/types'
import { clearSession } from '@/lib/session'

const API_BASE =
  (typeof process !== 'undefined' && process.env?.NEXT_PUBLIC_API_BASE) || '/api'

// Public (no auth) endpoints from the contract.
const PUBLIC_PATHS = new Set([
  '/api/auth/login',
  // Completing a 2FA challenge is unauthenticated by definition: the caller has
  // no session yet. It must be public so a wrong code's 401 surfaces as a login
  // failure instead of running handle401 (which would clear the session and
  // bounce the user to /session-expired).
  '/api/auth/login/2fa',
  '/api/health',
  '/api/version',
])

function isPublic(path: string): boolean {
  // /api/sub is public per contract. /api/auth/session and /api/auth/logout are
  // deliberately NOT public: session revalidation must carry the persisted
  // Bearer token so the backend can authoritatively accept or reject it (a 401
  // then clears the session via handle401).
  return PUBLIC_PATHS.has(path) || path === '/api/sub' || path === '/api/sub/merge'
}

export class ApiError extends Error {
  status: number
  body?: unknown
  constructor(message: string, status: number, body?: unknown) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.body = body
  }
}

function getToken(): string | null {
  if (typeof window === 'undefined') return null
  try {
    const raw = window.localStorage.getItem('ep_session')
    if (!raw) return null
    const parsed = JSON.parse(raw)
    return parsed?.token ?? null
  } catch {
    return null
  }
}

function handle401(requestToken: string | null): void {
  if (typeof window === 'undefined') return
  if (getToken() !== requestToken) return
  clearSession()
  // Avoid redirect loops if already on an auth page.
  const p = window.location.pathname.replace(/\/+$/, '') || '/'
  if (p !== '/' && p !== '/session-expired' && p !== '/unauthorized') {
    window.location.assign('/session-expired')
  }
}

interface RequestOptions {
  method?: string
  body?: unknown
  // when true, return raw Response text (for text/plain sub endpoints)
  raw?: boolean
  // when true, return the response body as an ArrayBuffer (binary downloads
  // like /api/backup where UTF-8 text decoding would corrupt the bytes).
  binary?: boolean
  // verbatim request body (Blob/File/string) sent as-is, bypassing JSON
  // encoding. Used by binary uploads like /api/restore where the backend reads
  // r.Body directly. Pair with `headers` to set the right Content-Type.
  rawBody?: BodyInit
  // extra headers merged onto the request. Caller-provided Content-Type wins
  // over the auto-detected default (JSON / text/plain).
  headers?: Record<string, string>
  // query params
  query?: Record<string, string | number | boolean | undefined | null>
  // skip auth header (e.g. login). Public paths already skip automatically.
  noAuth?: boolean
  signal?: AbortSignal
}

function buildUrl(path: string, query?: RequestOptions['query']): string {
  const relative = path.replace(/^\/?api(?:\/|$)/, '').replace(/^\/+/, '')
  const url = `${API_BASE.replace(/\/+$/, '')}/${relative}`
  if (!query) return url
  const params = new URLSearchParams()
  for (const [k, v] of Object.entries(query)) {
    if (v === undefined || v === null || v === '') continue
    params.append(k, String(v))
  }
  const qs = params.toString()
  return qs ? `${url}${url.includes('?') ? '&' : '?'}${qs}` : url
}

async function request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const url = buildUrl(path, opts.query)
  const headers: Record<string, string> = { ...(opts.headers || {}) }
  const skipAuth = opts.noAuth || isPublic(path.startsWith('/api') ? path : `/api/${path}`)
  const requestToken = skipAuth ? null : getToken()
  if (requestToken) headers['Authorization'] = `Bearer ${requestToken}`
  let body: BodyInit | undefined
  if (opts.rawBody !== undefined) {
    // Binary / verbatim upload: send the body as-is. Do not impose a
    // Content-Type unless the caller set one — for a raw File upload the
    // browser's sniffed type (e.g. application/octet-stream) is correct and
    // handleRestore reads r.Body directly regardless of Content-Type.
    body = opts.rawBody
  } else if (opts.body !== undefined) {
    if (typeof opts.body === 'string' && opts.raw) {
      body = opts.body
      if (!headers['Content-Type']) headers['Content-Type'] = 'text/plain'
    } else {
      if (!headers['Content-Type']) headers['Content-Type'] = 'application/json'
      body = JSON.stringify(opts.body)
    }
  }

  let resp: Response
  try {
    resp = await fetch(url, {
      method: opts.method || 'GET',
      headers,
      body,
      signal: opts.signal,
    })
  } catch (err) {
    // Network error / abort. Re-throw aborts as-is; wrap others.
    if (err instanceof DOMException && err.name === 'AbortError') throw err
    throw new ApiError(
      err instanceof Error ? err.message : 'Network request failed',
      0,
    )
  }

  if (resp.status === 401 && !skipAuth) {
    handle401(requestToken)
  }

  if (opts.binary && resp.ok) {
    return await resp.arrayBuffer() as T
  }

  if (opts.raw && resp.ok) return await resp.text() as T

  if (resp.status === 204) {
    return undefined as unknown as T
  }

  const ct = resp.headers.get('content-type') || ''
  let parsed: unknown
  if (ct.includes('application/json')) {
    parsed = await resp.json()
  } else {
    const text = await resp.text()
    try {
      parsed = text ? JSON.parse(text) : undefined
    } catch {
      parsed = text
    }
  }

  if (!resp.ok) {
    const msg =
      (parsed && typeof parsed === 'object' && 'error' in parsed
        ? String((parsed as Record<string, unknown>).error)
        : opts.raw && typeof parsed === 'string' && parsed ? parsed : `Request failed: ${resp.status}`)
    throw new ApiError(msg, resp.status, parsed)
  }

  return parsed as T
}

// ---------------------------------------------------------------------------
// 1. Auth
// ---------------------------------------------------------------------------
export const auth = {
  // login() posts { username?, password, remember }. When a username is
  // supplied and the account has 2FA enabled, the backend returns a 2FA
  // challenge ({ requires_2fa: true, challenge_token }) instead of a token —
  // the caller must then complete login2FA(). With no username the request
  // falls through to the legacy password-only path, which always returns the
  // immediate-success shape. The caller discriminates on `requires_2fa`.
  login: (username: string, password: string, remember: boolean) =>
    request<LoginResponse>('auth/login', {
      method: 'POST',
      body: { username, password, remember },
    }),
  // Completes a 2FA login started by login(). The challenge_token came from
  // the login() response; `code` is either a 6-digit TOTP or a one-time
  // backup code. On success the backend issues a real session token.
  login2FA: (challengeToken: string, code: string) =>
    request<{ token: string; expires_at: string }>('auth/login/2fa', {
      method: 'POST',
      body: { challenge_token: challengeToken, code },
    }),
  logout: () =>
    request<{ ok: true }>('auth/logout', { method: 'POST' }),
  // session() rehydrates the SPA. The backend (handleSession) echoes the
  // authenticator's per-token SessionInfo: username + role + real expiry. The
  // username/role let the UI gate admin-only affordances (Users nav, backup
  // buttons) without a second round-trip. role is "admin" | "operator" |
  // "viewer" (the backend defaults an empty role to admin for backward
  // compatibility with the legacy password-only path).
  session: () =>
    request<{ authenticated: true; expires_at: string; username?: string; role?: string }>('auth/session'),
}

// ---------------------------------------------------------------------------
// 2. Stats
// ---------------------------------------------------------------------------
export const assets = {
  due: (signal?: AbortSignal) => request<{ items: { kind: string; id: string; name: string; asset: import('./types').AssetMetadata }[]; total: number }>('assets/due', { signal }),
}

export const stats = {
  get: (signal?: AbortSignal) =>
    request<DashboardStats>('stats', { signal }),
}

// ---------------------------------------------------------------------------
// 3. Nodes
// ---------------------------------------------------------------------------
export interface NodeListParams {
  selection_id?: string
  name_template?: string
  capability?: string
	batch?: string
  search?: string
  protocol?: string
  region?: string
  country?: string
  status?: NodeStatus | string
  tier?: string
  sort?: string
  dir?: 'asc' | 'desc'
  page?: number
  size?: number
  source?: string
  sourceId?: string
  anonymity?: string
  enabled?: boolean
}

export type NodeInput = Partial<ProxyNode> & { relayIds?: string[]; username?: string; password?: string; enabled?: boolean }

export const nodes = {
  aggregate: (params: NodeListParams & { by: string }, signal?: AbortSignal) => request<{ items: import('./types').NodeAggregate[]; total: number; nodeTotal: number }>('nodes/aggregate', { query: { ...params }, signal }),
  request: (id: string, body: { url: string; method: string; headers: Record<string, string> }, signal?: AbortSignal) => request<import('./types').ProxyRequestResult>(`nodes/${encodeURIComponent(id)}/request`, { method: 'POST', body, signal }),
  cleanupStatus: (signal?: AbortSignal) => request<{ lastRun: string; removed: number; protected: number; error?: string }>('nodes/cleanup-status', { signal }),
  list: (params: NodeListParams = {}, signal?: AbortSignal) =>
    request<Paginated<ProxyNode>>('nodes', { query: params as RequestOptions['query'], signal }),
  get: (id: string, signal?: AbortSignal) =>
    request<ProxyNode>(`nodes/${encodeURIComponent(id)}`, { signal }),
  create: (body: NodeInput & { name: string; protocol: string; host: string; port: number }) =>
    request<ProxyNode>('nodes', { method: 'POST', body }),
  update: (id: string, body: NodeInput) =>
    request<ProxyNode>(`nodes/${encodeURIComponent(id)}`, { method: 'PUT', body }),
  remove: (id: string) =>
    request<void>(`nodes/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  probe: (id: string) =>
    request<{
      latency: number
      healthy: boolean
      error?: string
      country?: string
      countryCode?: string
      region?: string
    }>(
      `nodes/${encodeURIComponent(id)}/probe`,
      { method: 'POST' },
    ),
  blacklist: (id: string) =>
    request<ProxyNode>(`nodes/${encodeURIComponent(id)}/blacklist`, { method: 'POST' }),
  enable: (id: string) =>
    request<ProxyNode>(`nodes/${encodeURIComponent(id)}/enable`, { method: 'POST' }),
  disable: (id: string) =>
    request<ProxyNode>(`nodes/${encodeURIComponent(id)}/disable`, { method: 'POST' }),
  bulk: (ids: string[], action: 'probe' | 'blacklist' | 'enable' | 'disable' | 'remove' | 'pin' | 'unpin' | 'retain' | 'unretain') =>
    request<{ affected: number; errors?: { id: string; error: string }[] }>('nodes/bulk', {
      method: 'POST',
      body: { ids, action },
    }),
  regions: (signal?: AbortSignal) =>
    request<string[]>('nodes/regions', { signal }),
  // export() downloads the filtered node list as CSV. Returns the raw CSV
  // text (the response is text/csv with Content-Disposition: attachment), so
  // the caller can turn it into a Blob and trigger a browser download. Pass
  // the same filters the table currently shows so the CSV matches the view.
  export: (params: NodeListParams = {}, format: 'csv' | 'plain' = 'csv') =>
    request<string>('nodes/export', {
      query: { ...params, format } as RequestOptions['query'],
      raw: true,
    }),
}

// ---------------------------------------------------------------------------
// 4. Sources
// ---------------------------------------------------------------------------
export interface SourceInput {
  asset?: import('./types').AssetMetadata
  extractRegex?: string
  name: string
  url: string
  format?: string
  refreshInterval?: string
  enabled?: boolean
  scheme?: string
  timeout_s?: number
}

export const sources = {
  catalog: (signal?: AbortSignal) => request<SourceCatalogItem[]>('sources/catalog', { signal }),
  list: (signal?: AbortSignal) => request<Source[]>('sources', { signal }),
  create: (body: SourceInput) =>
    request<Source>('sources', { method: 'POST', body }),
  update: (id: string, body: Partial<SourceInput>) =>
    request<Source>(`sources/${encodeURIComponent(id)}`, { method: 'PUT', body }),
  remove: (id: string) =>
    request<void>(`sources/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  refresh: (id: string) =>
    request<{ job_id: string }>(`sources/${encodeURIComponent(id)}/refresh`, {
      method: 'POST',
    }),
  refreshAll: () =>
    request<{ job_id: string }>('sources/refresh-all', { method: 'POST' }),
}

export interface SourceCatalogItem {
  name: string
  url: string
  homepage: string
  scheme: string
  extractRegex?: string
  large: boolean
}

// ---------------------------------------------------------------------------
// 5. Import
// ---------------------------------------------------------------------------
export const importer = {
  parse: (content: string, format?: string, signal?: AbortSignal, bareScheme?: string) =>
    request<ImportParseResult>('import/parse', {
      method: 'POST',
      body: { content, format, bareScheme },
      signal,
    }),
  import: (content: string, format?: string, bareScheme?: string) =>
    request<ImportResult>('import', {
      method: 'POST',
      body: { content, format, bareScheme },
    }),
}

// ---------------------------------------------------------------------------
// 6. Health Check / Diagnostics jobs
// ---------------------------------------------------------------------------
export const check = {
  start: (batch?: string) => request<{ job_id: string }>('check', { method: 'POST', query: batch ? { batch } : undefined }),
  active: (signal?: AbortSignal, latest = false) =>
    request<ActiveCheck | Record<string, never>>('check/active', { signal, query: latest ? { latest: true } : undefined }),
  status: (jobId: string, signal?: AbortSignal) =>
    request<CheckJobStatus>('check/active', { query: { job_id: jobId }, signal }),
}

// ---------------------------------------------------------------------------
// 7. Events / Logs / Traffic / Diagnostics
// ---------------------------------------------------------------------------
export const events = {
  list: (limit = 50, signal?: AbortSignal) =>
    request<HealthEvent[]>('events', { query: { limit }, signal }),
}

export const logs = {
  list: (params: { limit?: number; level?: string; search?: string; proxy_id?: string; client_id?: string; target?: string; stage?: string; connection_id?: string; profile?: string; after?: number } = {}, signal?: AbortSignal) =>
    request<Paginated<LogEntry> & { dropped?: number }>('logs', { query: params as RequestOptions['query'], signal }),
}

export const traffic = {
  list: (hours = 24, signal?: AbortSignal) =>
    request<TrafficData[]>('traffic', { query: { hours }, signal }),
}

export const diagnostics = {
  checkCoverage: (signal?: AbortSignal) => request<CheckCoverage>('diagnostics/check-coverage', { signal }),
  problematic: (limit = 5) =>
    request<ProxyNode[]>('diagnostics/problematic', { query: { limit } }),
  topTraffic: (limit = 5) =>
    request<ProxyNode[]>('diagnostics/top-traffic', { query: { limit } }),
  errorDistribution: (signal?: AbortSignal) =>
    request<ErrorDistribution[]>('diagnostics/error-distribution', { signal }),
  latencyDistribution: (signal?: AbortSignal) =>
    request<LatencyDistribution[]>('diagnostics/latency-distribution', { signal }),
  reconnect: () =>
    request<{ ok: true }>('diagnostics/reconnect', { method: 'POST' }),
}

// ---------------------------------------------------------------------------
// 8. Config
// ---------------------------------------------------------------------------
export const config = {
  get: (signal?: AbortSignal) => request<Settings & { hasPassword?: boolean }>('config', { signal }),
  save: (body: Partial<Settings>) =>
    request<{ ok: true; requiresReload: boolean }>('config', {
      method: 'PUT',
      body,
    }),
  reload: () => request<{ ok: true; requiresReload: boolean }>('config/reload', { method: 'POST' }),
  // export() downloads the full runtime config as YAML. By default secrets are
  // redacted; pass includeSecrets to receive credentials verbatim (admin-only on
  // the backend regardless). Returns the raw YAML text so the caller can turn
  // it into a Blob + browser download.
  export: (includeSecrets = false) =>
    request<string>('config/export', {
      query: includeSecrets ? { include_secrets: 'true' } : undefined,
      raw: true,
    }),
  // import() uploads a full config YAML body, replacing the live config. The
  // backend validates + applies defaults + persists + hot-swaps via the save
  // hook. Returns reloadRequired (import always may require a restart since it
  // can change mode/ports).
  import: (yaml: string) =>
    request<{ ok: true; reloadRequired: boolean }>('config/import', {
      method: 'POST',
      rawBody: yaml,
      headers: { 'Content-Type': 'text/yaml; charset=utf-8' },
    }),
}

// ---------------------------------------------------------------------------
// 8b. Entry API Keys (per-client key management)
// ---------------------------------------------------------------------------
export interface EntryKeyInput {
  name: string
  key: string
  replace?: boolean
}

export const clients = {
 list: (signal?: AbortSignal, profile?: string) => request<{items: ManagedClient[]}>('entry/clients', {signal, query:{profile}}),
 create: (body: {name: string; policy: ClientPolicy}, profile?: string) => request<{client: ManagedClient; key: string}>('entry/clients', {method:'POST', body, query:{profile}}),
 update: (id: string, body: {name: string; policy: ClientPolicy}, profile?: string) => request<{client: ManagedClient; key: string}>(`entry/clients/${encodeURIComponent(id)}`, {method:'PUT',body,query:{profile}}),
 rotate: (id: string, profile?: string) => request<{client: ManagedClient; key: string}>(`entry/clients/${encodeURIComponent(id)}/rotate-key`, {method:'POST',query:{profile}}),
 usage: (id: string, signal?: AbortSignal, profile?: string) => request<ClientUsage>(`entry/clients/${encodeURIComponent(id)}/usage`, {signal,query:{profile}}),
}
export const business = {
 sessions: (clientId: string, profile: string, signal?: AbortSignal) => request<{items: ProxySession[]}>('sessions', {query: {clientId, profile}, signal}),
 receipts: (clientId: string, profile: string, signal?: AbortSignal) => request<{items: FeedbackReceipt[]}>('client/receipts', {query: {clientId, profile}, signal}),
 rotate: (clientId: string, profile: string, id: string, generation: number, idempotencyKey: string) => request<ProxySession>(`sessions/${encodeURIComponent(id)}/rotate`, {method: 'POST', query: {clientId, profile}, body: {generation, idempotencyKey}}),
 feedback: (clientId: string, profile: string, body: {receipt: string; nodeId: string; target: string; cooldownSeconds: number}) => request<void>('feedback', {method: 'POST', query: {clientId, profile}, body}),
}
export const entryKeys = {
  list: (signal?: AbortSignal) =>
    request<{ keys: APIKeyConfig[] }>('entry/keys', { signal }),
  create: (body: EntryKeyInput) =>
    request<APIKeyConfig>('entry/keys', { method: 'POST', body }),
  remove: (name: string) =>
    request<void>(`entry/keys/${encodeURIComponent(name)}`, { method: 'DELETE' }),
}

// ---------------------------------------------------------------------------
// 8c. Distribute (distributor mode — node distribution via API)
// ---------------------------------------------------------------------------
export const distribute = {
  get: (params: DistributeParams = {}, signal?: AbortSignal) =>
    request<DistributeResult>('distribute', { query: params as RequestOptions['query'], signal }),
  download: (params: DistributeParams, signal?: AbortSignal) =>
    request<string>('distribute', { query: params as RequestOptions['query'], raw: true, signal }),
  refresh: (ids: string[]) =>
    request<DistributeRefreshResult>('distribute/refresh', {
      method: 'POST',
      body: { ids },
    }),
  stats: (signal?: AbortSignal, probe_view?: string) =>
    request<DistributeStats>('distribute/stats', { signal, query: { probe_view } }),
}

// ---------------------------------------------------------------------------
// 9. Groups / Subscriptions
// ---------------------------------------------------------------------------
export const groups = {
  byCountry: (signal?: AbortSignal) =>
    request<CountryTierGroup[]>('groups', { query: { by: 'country' }, signal }),
  byTier: (signal?: AbortSignal) =>
    request<CountryTierGroup[]>('groups', { query: { by: 'tier' }, signal }),
  byRegion: (signal?: AbortSignal) =>
    request<RegionGroup[]>('groups', { query: { by: 'region' }, signal }),
}

export const sub = {
  pac: (params: { token: string; host: string; profile?: string }) => request<string>('sub/pac', { query: params, raw: true }),
  meta: (signal?: AbortSignal, probe_view?: string) => request<SubMeta>('sub/meta', { signal, query: { probe_view } }),
  // Returns text (clash YAML, v2ray base64, plain uri list, or iOS conf).
  // The format union mirrors the six subscription formats the backend
  // renders (docs/API_CONTRACT.md §9).
  download: (params: {
    scenario?: string
    unique_exit_ip?: boolean
    unknown_exit_ip?: 'exclude' | 'include'
    probe_view?: string
    selection_id?: string
    name_template?: string
    format: 'clash' | 'v2ray' | 'plain' | 'surge' | 'quantumult' | 'loon' | 'sing-box' | 'mihomo'
    group?: string
    country?: string
    tier?: string
    alive?: boolean
    limit?: number
    sort?: 'latency' | 'quality' | 'country' | string
    token?: string
  }, signal?: AbortSignal) =>
    request<string>('sub', { query: params as RequestOptions['query'], raw: true, signal }),
}

// ---------------------------------------------------------------------------
// 10. System
// ---------------------------------------------------------------------------
export const system = {
  health: () => request<SystemHealth>('health'),
  version: () => request<VersionInfo>('version'),
  // backup() downloads a complete database snapshot (POST /api/backup streams
  // the store image with Content-Disposition: astroxy-<ts>.db). Returns the raw
  // octet-stream bytes as an ArrayBuffer so the caller can wrap them in a Blob
  // + browser download. Admin-only on the backend (rbacAllowed gates /api/backup).
  backup: () =>
    request<ArrayBuffer>('backup', { method: 'POST', binary: true }),
  // restore() uploads a previously-downloaded snapshot File as the raw request
  // body — the backend (handleRestore) reads r.Body directly, NOT multipart. It
  // writes a pre-restore safety copy, rebuilds the live store in place, and
  // returns reloadRequired:true (the operator should restart to guarantee
  // every subsystem re-reads the restored data). Admin-only.
  restore: (file: File) =>
    request<{ ok: true; reloadRequired: boolean; restoredAt: string }>('restore', {
      method: 'POST',
      rawBody: file,
    }),
}

// ---------------------------------------------------------------------------
// 11. Users (RBAC + 2FA)
// ---------------------------------------------------------------------------
// Mirrors internal/api/users.go. All routes are admin-only on the backend
// (rbacAllowed gates /api/users*), so callers need not gate client-side — but
// the Users nav item is already hidden for non-admins (app-sidebar.tsx).
export const users = {
  // GET /api/users → 200 { items, total }
  list: (signal?: AbortSignal) =>
    request<Paginated<ManagedUser>>('users', { signal }),
  // GET /api/users/{id}
  get: (id: string, signal?: AbortSignal) =>
    request<ManagedUser>(`users/${encodeURIComponent(id)}`, { signal }),
  // POST /api/users → 201 with the created user (password is hashed, never echoed)
  create: (body: { username: string; password: string; role: string; disabled?: boolean }) =>
    request<ManagedUser>('users', { method: 'POST', body }),
  // PUT /api/users/{id} — partial update; username is immutable. role/disabled
  // both go through last-admin guards (409 "cannot demote/disable the last admin").
  update: (id: string, body: { role?: string; disabled?: boolean }) =>
    request<ManagedUser>(`users/${encodeURIComponent(id)}`, { method: 'PUT', body }),
  // DELETE /api/users/{id} → 204. Self-deletion + last-admin both 409.
  remove: (id: string) =>
    request<void>(`users/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  // POST /api/users/{id}/change-password — body { new_password }. Hashes + persists.
  changePassword: (id: string, newPassword: string) =>
    request<{ ok: true }>(`users/${encodeURIComponent(id)}/change-password`, {
      method: 'POST',
      body: { new_password: newPassword },
    }),
  // Two-phase enable-2fa via the single endpoint POST /api/users/{id}/enable-2fa:
  //   - no code → phase 1: backend mints a provisional secret + otpauth URI and
  //     returns { secret, otpauth_uri }. The frontend renders a QR (qrcode lib)
  //     for the user to import, then collects a 6-digit code and calls again.
  //   - with code → phase 2: backend validates, finalizes TotpEnabled, and
  //     returns the one-time backup codes { ok: true, backup_codes: [...] }.
  // A 409 means 2FA is already enabled; 400 means no provisional secret yet.
  enable2FA: (id: string, code?: string) =>
    request<Enable2FASecretResponse | Enable2FAConfirmResponse>(
      `users/${encodeURIComponent(id)}/enable-2fa`,
      { method: 'POST', body: code ? { code } : {} },
    ),
  // POST /api/users/{id}/disable-2fa — clears secret + enabled + backup codes.
  disable2FA: (id: string) =>
    request<{ ok: true }>(`users/${encodeURIComponent(id)}/disable-2fa`, { method: 'POST' }),
}

// ---------------------------------------------------------------------------
// WebSocket client for /api/ws
// ---------------------------------------------------------------------------
type WSEventHandler = (type: string, payload: unknown) => void

export class WSClient {
  private url: string
  private socket: WebSocket | null = null
  private socketToken: string | null = null
  private revalidateOnOpen = false
  private handlers = new Set<WSEventHandler>()
  private reconnectDelay = 1000
  private maxReconnectDelay = 15000
  private shouldReconnect = true
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null
  // Consecutive reconnect attempts since the last successful onopen. After
  // maxReconnectAttempts we give up (shouldReconnect=false) so a permanently
  // unreachable backend does not spin the tab forever; a fresh subscribe()
  // resets it.
  private reconnectAttempts = 0
  private maxReconnectAttempts = 20
  /** Revalidate the current identity after a rejected or revoked connection. */
  onAuthStale?: () => void
  onConnect?: () => void
  onPause?: () => void
  /** Optional hook fired once reconnects are exhausted (backend gone). */
  onDisconnect?: () => void

  constructor(path = '/api/ws') {
    if (typeof window !== 'undefined') {
      const url = new URL(buildUrl(path), window.location.origin)
      url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
      this.url = url.toString()
    } else {
      this.url = buildUrl(path).replace(/^http/, 'ws')
    }
  }

  connect(): void {
    if (typeof window === 'undefined') return
    if (this.socket && (this.socket.readyState === WebSocket.OPEN || this.socket.readyState === WebSocket.CONNECTING)) {
      return
    }
    // Browsers cannot set custom headers on WebSocket, so the session token is
    // passed as a ?token= query param (the backend authMiddleware accepts it).
    // getToken() is re-read on every connect so a refreshed session token
    // (e.g. after a silent re-login) is used on the next reconnect rather than
    // a stale one that would keep failing the handshake.
    const token = getToken()
    const url = token ? `${this.url}?token=${encodeURIComponent(token)}` : this.url
    let everOpened = false
    this.socketToken = token
    try {
      this.socket = new WebSocket(url)
    } catch {
      this.revalidateOnOpen = true
      this.onPause?.()
      this.scheduleReconnect()
      return
    }
    const socket = this.socket
    socket.onopen = () => {
      if (this.socket !== socket) return
      everOpened = true
      if (this.revalidateOnOpen && token && getToken() === token) this.onAuthStale?.()
      this.revalidateOnOpen = false
      this.onConnect?.()
      // Successful handshake: reset the backoff base and the consecutive-failure
      // counter so the next drop starts fresh rather than from an inflated delay.
      this.reconnectDelay = 1000
      this.reconnectAttempts = 0
    }
    socket.onmessage = (ev) => {
      if (this.socket !== socket) return
      if (getToken() !== token) {
        this.syncSession()
        return
      }
      try {
        const data = JSON.parse(typeof ev.data === 'string' ? ev.data : '{}')
        const type = typeof data === 'object' && data ? data.type : undefined
        const payload = typeof data === 'object' && data ? data : null
        if (type) {
          this.handlers.forEach((h) => h(type, payload))
        }
      } catch {
        // ignore non-JSON frames
      }
    }
    socket.onclose = (event) => {
      if (this.socket !== socket) return
      this.socket = null
      this.revalidateOnOpen = true
      this.onPause?.()
      if (token && getToken() === token && (!everOpened || [4001, 4003, 1013].includes(event?.code))) {
        this.onAuthStale?.()
      }
      if (this.shouldReconnect) this.scheduleReconnect()
    }
    socket.onerror = () => {
      if (this.socket === socket) socket.close()
    }
  }

  private scheduleReconnect() {
    if (this.reconnectTimer) return
    if (!this.shouldReconnect) return
    this.reconnectAttempts += 1
    // Cap consecutive reconnect attempts: a backend that has been down for many
    // minutes should not spin the tab forever. After the cap we stop trying and
    // fire onDisconnect so the UI can surface "connection lost" instead of
    // silently retrying in the background. A fresh subscribe() re-arms.
    if (this.reconnectAttempts > this.maxReconnectAttempts) {
      this.shouldReconnect = false
      if (this.onDisconnect) this.onDisconnect()
      return
    }
    // Exponential backoff with ±50% jitter (full jitter over [base/2, base)) to
    // avoid the thundering-herd reconnect storm when many tabs reconnect after
    // a shared backend blip. The base (this.reconnectDelay) keeps doubling so
    // the average delay still grows exponentially across attempts. Jitter is
    // computed from the CURRENT base BEFORE doubling so the first reconnect
    // after a 1000ms drop lands in ~0.5-1.0s (not 1-2s).
    const jitter = this.reconnectDelay * (0.5 + Math.random() * 0.5)
    this.reconnectDelay = Math.min(this.reconnectDelay * 2, this.maxReconnectDelay)
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null
      this.connect()
    }, jitter)
  }

  syncSession(): void {
    const token = getToken()
    if (this.socketToken === token) return
    this.disconnect()
    if (token && this.handlers.size > 0) {
      this.shouldReconnect = true
      this.connect()
    }
  }

  retry(): void {
    if (this.handlers.size === 0) return
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
    this.shouldReconnect = true
    this.reconnectAttempts = 0
    this.reconnectDelay = 1000
    this.connect()
  }

  subscribe(handler: WSEventHandler): () => void {
    this.handlers.add(handler)
    if (this.handlers.size === 1) {
      // A new subscriber (handlers went 0→1) re-arms the client in case a
      // previous run exhausted reconnects and flipped shouldReconnect=false.
      this.shouldReconnect = true
      this.reconnectAttempts = 0
      this.reconnectDelay = 1000
      this.connect()
    }
    return () => {
      this.handlers.delete(handler)
      if (this.handlers.size === 0) this.disconnect()
    }
  }

  disconnect(): void {
    this.shouldReconnect = false
    this.reconnectAttempts = 0
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
    if (this.socket) {
      this.socket.onclose = null
      this.socket.onopen = null
      this.socket.onmessage = null
      this.socket.onerror = null
      this.socket.close()
      this.socket = null
      this.onPause?.()
    }
    this.socketToken = null
    this.revalidateOnOpen = false
  }

  // Typed convenience helpers.
  onCheckProgress(h: (e: WSCheckProgress) => void) {
    return this.subscribe((type, payload) => {
      if (type === 'check.progress') h(payload as WSCheckProgress)
    })
  }
  onCheckDone(h: (e: WSCheckDone) => void) {
    return this.subscribe((type, payload) => {
      if (type === 'check.done') h(payload as WSCheckDone)
    })
  }
  onLog(h: (e: WSLogEvent) => void) {
    return this.subscribe((type, payload) => {
      if (type === 'log') h(payload as WSLogEvent)
    })
  }
  onTraffic(h: (e: WSTrafficEvent) => void) {
    return this.subscribe((type, payload) => {
      if (type === 'traffic') h(payload as WSTrafficEvent)
    })
  }
  onNodeEvent(h: (e: WSNodeEvent) => void) {
    return this.subscribe((type, payload) => {
      if (type === 'node.event') h(payload as WSNodeEvent)
    })
  }
  onFetch(h: (e: WSFetchStart | WSFetchDone | WSFetchError, type: 'fetch.start' | 'fetch.done' | 'fetch.error') => void) {
    return this.subscribe((type, payload) => {
      if (type === 'fetch.start' || type === 'fetch.done' || type === 'fetch.error') {
        h(payload as WSFetchStart | WSFetchDone | WSFetchError, type)
      }
    })
  }
}

// Singleton WS client for app-wide use.
let _wsClient: WSClient | null = null
export function getWSClient(): WSClient {
  if (!_wsClient) {
    const ws = new WSClient()
    // A failed upgrade can be a network or Origin error; only REST 401 revokes the session.
    ws.onAuthStale = () => {
      void auth.session().catch(() => {})
    }
    ws.onConnect = () => {
      if (typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent('ws:connected'))
      }
    }
    ws.onPause = () => {
      if (typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent('ws:paused'))
      }
    }
    ws.onDisconnect = () => {
      if (typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent('ws:disconnected'))
      }
    }
    _wsClient = ws
  }
  return _wsClient
}

// Aggregated API surface.
export interface ProbeMatrixQuery { search?: string; page?: number; size?: number; node_id?: string; agent_a?: string; state_a?: string; source_ip_a?: string; agent_b?: string; state_b?: string; source_ip_b?: string; comparable?: boolean; summary?: boolean }
export const probes = {
  matrix: (query: ProbeMatrixQuery, signal?: AbortSignal) => request<ProbeMatrix>('probes/matrix', { query: { ...query }, signal }),
  list: (signal?: AbortSignal) => request<ProbeAgent[]>('probes', { signal }),
  create: (body: ProbeSettings) => request<{ agent: ProbeAgent; token: string; config: ProbeDeployment }>('probes', { method: 'POST', body }),
  update: (agent: ProbeSettings & { id: string }) => request<void>(`probes/${encodeURIComponent(agent.id)}`, { method: 'PUT', body: agent }),
  remove: (id: string) => request<void>(`probes/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  rotate: (id: string) => request<{ token: string; config: ProbeDeployment }>(`probes/${encodeURIComponent(id)}/token`, { method: 'POST' }),
  start: (id: string, node_ids?: string[]) => request<ProbeRun>(`probes/${encodeURIComponent(id)}/check`, { method: 'POST', body: { node_ids } }),
  cancel: (id: string) => request<void>(`probes/${encodeURIComponent(id)}/cancel`, { method: 'POST' }),
  results: (id: string, query: { source_ip?: string; state?: string; page?: number; size?: number; search?: string; node_id?: string; summary?: boolean }, signal?: AbortSignal) => request<Paginated<ProbeResult> & { coverage?: ProbeCoverage }>(`probes/${encodeURIComponent(id)}/results`, { query, signal }),
  exportUsable: (id: string, source_ip: string, filters: { search?: string; state?: string } = {}) => request<string>(`probes/${encodeURIComponent(id)}/results`, { query: { format: 'plain', source_ip, ...filters }, raw: true }),
  exportMatrix: (query: ProbeMatrixQuery, export_agent: string) => request<string>('probes/matrix', { query: { ...query, export_agent, format: 'plain' }, raw: true }),
}

export const alerts = { status: () => request<{ items: import('./types').AlertDelivery[]; error?: string }>('alerts') }

export const selections = {
 list: (signal?: AbortSignal) => request<{ items: import('./types').SelectionRecord[]; references: Record<string, string[]> }>('selections', { signal }),
 save: (record: import('./types').SelectionRecord) => request<import('./types').SelectionRecord>(record.id ? `selections/${encodeURIComponent(record.id)}` : 'selections', { method: record.id ? 'PUT' : 'POST', body: record }),
 remove: (id: string, version: number) => request<void>(`selections/${encodeURIComponent(id)}`, { method: 'DELETE', query: { version } }),
 preview: (spec: import('./types').SelectionSpec) => request<{ items: ProxyNode[]; total: number; excluded: number }>('selections/preview', { method: 'POST', body: spec }),
}

export const grants = {
 list: (signal?: AbortSignal) => request<{ items: import('./types').SubscriptionGrant[] }>('subscription-grants', { signal }),
 create: (body: Omit<import('./types').SubscriptionGrant, 'id' | 'version' | 'createdAt' | 'disabled'>) => request<{ grant: import('./types').SubscriptionGrant; path: string }>('subscription-grants', { method: 'POST', body }),
 rotate: (id: string, version: number, graceSeconds: number) => request<{ grant: import('./types').SubscriptionGrant; path: string }>(`subscription-grants/${encodeURIComponent(id)}/rotate`, { method: 'POST', body: { version, graceSeconds } }),
 revoke: (id: string, version: number) => request<void>(`subscription-grants/${encodeURIComponent(id)}`, { method: 'DELETE', query: { version } }),
 audit: (id: string, signal?: AbortSignal) => request<{ items: import('./types').SubscriptionAudit[] }>(`subscription-grants/${encodeURIComponent(id)}/audit`, { signal }),
}

export const connections = {
 dryRun: (body: { target: string; profile: string; clientId: string; username: string }) => request<import('./types').DryRunResult>('route/dry-run', { method: 'POST', body }),
 list: (params: { search?: string; page?: number; size?: number }, signal?: AbortSignal) => request<{ items: import('./types').LiveConnection[]; total: number }>('connections', { query: params, signal }),
 close: (ids: string[]) => request<{ closed: number }>('connections/close', { method: 'POST', body: { ids } }),
}

export const api = {
 connections,
 grants,
  selections,
  assets,
  alerts,
  probes,
  auth,
  stats,
  nodes,
  sources,
  importer,
  check,
  events,
  logs,
  traffic,
  diagnostics,
  config,
  entryKeys,
  business,
  clients,
  distribute,
  groups,
  sub,
  system,
  users,
}

export default api
