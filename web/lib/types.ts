// Type definitions for Astroxy UI.
// These mirror the JSON shapes defined in docs/API_CONTRACT.md (v2).
// Fields the backend may omit are marked optional so the UI degrades gracefully.

export type NodeStatus =
  | 'healthy'
  | 'pending'
  | 'unavailable'
  | 'blacklisted'
  | 'disabled'

export type Protocol = 'HTTP' | 'HTTPS' | 'SOCKS5' | 'SOCKS4' | 'SS' | 'VMess' | 'Trojan' | 'VLESS' | 'TUIC' | 'Hysteria2' | 'AnyTLS'

export type SpeedTier = 'ultrafast' | 'fast' | 'medium' | 'slow' | 'auto'

export type Anonymity = 'transparent' | 'anonymous' | 'elite' | 'unknown'

export type SourceType =
  | 'subscription'
  | 'manual'
  | 'list'
  | 'geonode'
  | 'clash'
  | 'base64'

export type SourceFormat = 'auto' | 'base64' | 'clash' | 'json' | 'raw'

export type SourceStatus = 'active' | 'error' | 'refreshing' | 'disabled'

export type SourceQuality = 'excellent' | 'good' | 'fair' | 'poor' | 'unknown'

export type ImportFormat = 'auto' | 'raw' | 'base64' | 'clash' | 'json' | 'csv'

export type HealthEventType =
  | 'healthy'
  | 'unhealthy'
  | 'recovered'
  | 'blacklisted'

export type LogLevel = 'info' | 'warn' | 'error'

export interface ProbeObservation {
  skipped?: string
  checkedAt: string
  durationMs: number
  steps: { stage: string; target?: string; state: string; durationMs: number; timeoutMs?: number; error?: string }[]
}

export interface CheckCoverage {
  total: number; healthy: number; failed: number; pending: number; expired: number
  unsupported: number; blocked: number; disabled: number; blacklisted: number
}

export interface AssetMetadata { vendor?: string; costMinor?: number; currency?: string; billingCycle?: string; expiresAt?: string; notes?: string }

export interface ProxyNode {
 allowedClientIds?: string[]
  pinned?: boolean
  retained?: boolean
  asset?: AssetMetadata
  relayPath?: string[]
  discoveries?: { id: string; name: string; firstSeen: string; lastSeen: string }[]
  healthView?: string
  capabilities?: {
    probe: { supported: boolean; reason?: string }
    forward: { supported: boolean; reason?: string }
    exports: Record<string, { supported: boolean; reason?: string }>
    insecureTLS: boolean
  }
  recentForward?: { since: string; until: string; success: number; failure: number }
  scenarios?: ScenarioResult[]
  stability?: { samples: number; successes: number; transitions: number; since: string | null; until: string | null }
  observation?: ProbeObservation
  lastCheck?: string | null
  healthExpiresAt?: string | null
  egressIP?: string

  id: string
  name: string
  protocol: Protocol
  host?: string
  port?: number
  region?: string
  country?: string
  countryCode?: string
  status: NodeStatus
  statusReason?: string
  enabled?: boolean
  latency: number
  activeConnections?: number
  successCount: number
  failureCount: number
  forwardSuccessCount?: number
  forwardFailureCount?: number
  source?: string
  sourceId?: string
  latestError?: string | null
  uploadTotal?: number
  downloadTotal?: number
  lastSuccessAt?: string | null
  lastFailureAt?: string | null
  createdAt?: string
  speedTier?: SpeedTier
  anonymity?: Anonymity
  /** IP-quality score (0-100, 100=residential; 0=not evaluated). Offline-only. */
  ipQualityScore?: number
  /** IP-quality type: residential | datacenter | vpn | tor | proxy | unknown. */
  ipQualityType?: string
  ipQualityStatus?: string
  /** Exit IP's Autonomous System number (0 when unknown). */
  asn?: number
  /** Exit IP's AS organization name. */
  asOrg?: string
  raw?: string
  /**
   * Canonical v2ray share-link URI (ss://, vmess://, trojan://, vless://, …)
   * built server-side from the stored credentials + transport. Empty for
   * schemes with no share-link form. The "copy URI" control copies this
   * verbatim — it round-trips back into a v2ray client, unlike the old
   * scheme://host:port reconstruction which dropped credentials/transport.
   */
  uri?: string
}

export interface Source {
  asset?: AssetMetadata
  extractRegex?: string
  lastYield?: { at: string; parsed: number; new: number; existing: number; duplicate: number; skipped: number }
  associatedCount?: number
  checkedCount?: number
  healthyCount?: number
  scoredCount?: number
  highQualityCount?: number
  consecutiveErrors?: number
  qualityUpdatedAt?: string | null
  id: string
  name: string
  url: string
  type?: SourceType
  format?: SourceFormat
  status: SourceStatus
  enabled?: boolean
  scheme?: string
  timeout_s?: number
  refreshInterval?: string
  lastRefresh?: string | null
  nextRefresh?: string | null
  nodeCount: number
  quality?: SourceQuality
  lastError?: string | null
}

export interface TrafficData {
  timestamp: string
  upload: number
  download: number
}

export interface HealthEvent {
  id: string
  nodeId: string
  nodeName: string
  type: HealthEventType
  timestamp: string
  message: string
}

export interface DashboardStats {
  probeSuccessCount?: number
  probeFailureCount?: number
  forwardSuccessCount?: number
  forwardFailureCount?: number
  totalNodes: number
  healthyNodes: number
  pendingNodes: number
  unavailableNodes: number
  blacklistedNodes: number
  disabledNodes?: number
  currentUploadSpeed: number
  currentDownloadSpeed: number
  totalUpload: number
  totalDownload: number
  byStatus?: Record<string, number>
  byProtocol?: Record<string, number>
  byRegion?: Record<string, number>
  byCountry?: Record<string, number>
  byTier?: Record<string, number>
}

// Settings (contract section 8). Numbers/strings kept as the form needs them.
export type LogLevelSetting = 'debug' | 'info' | 'warn' | 'error'
export type Strategy =
  | 'round-robin'
  | 'random'
  | 'least-latency'
  | 'least-connections'
  | 'weighted'
export type GeoIPDatabase = 'maxmind' | 'ipinfo' | 'ip2location'

export interface APIKeyConfig {
    id?: string
  name: string
  key: string
}

export interface RuleConfig {
  match: string
  action: 'proxy' | 'direct' | 'reject'
  target?: string
}

export interface ProbeTarget { url: string; status: number; bodyContains: string }

export interface ListenerProfile {
  id?: string
    smartGroupId?: string
  name: string
  bindAddress: string
  portStart: number
  portEnd: number
  countries: string[] | null
  qualityTypes: string[] | null
  minQuality: number
  tags: string[] | null
  strategy: Strategy | ''
  stickyEnabled: boolean
  stickyTTLSeconds: number
  dynamicRouting: boolean
  maxDynamicSessions: number
  apiKeys: APIKeyConfig[]
  rules: RuleConfig[] | null
}

export interface Settings {
  engine?: EngineSettings
  alerts?: AlertSettings
  scenarios?: ScenarioTemplate[] | null
	connectTimeoutSeconds?: number
	hedgeDelayMilliseconds?: number
	listenerProfiles?: ListenerProfile[]
  subscription?: { title: string; updateIntervalHours: number }
  subscriptionTemplates?: { singBox: string; mihomo: string }
  checkTargets?: ProbeTarget[] | null
  outbound?: { proxyAllowedCIDRs: string[] | null; fetchAllowedCIDRs: string[] | null; allowInsecureProxyTLS?: boolean; fetchProxy?: string; proxyDNS?: string }
  cleanup?: { enabled: boolean; failures: number; afterSeconds: number; cooldownSeconds: number; offlineGraceSeconds?: number }
  requiresReload?: boolean
  systemName: string
  logLevel: LogLevelSetting
  enableMetrics: boolean
  mode: string
  httpPort: number
  socksPort: number
  bindAddress: string
  allowLan: boolean
  enableMultiPort: boolean
  portRangeStart: number
  portRangeEnd: number
  strategy: Strategy
  maxRetries: number
  retryDelay: number // ms
  healthCheckInterval: number // seconds
  healthCheckTimeout: number // seconds
  unhealthyThreshold: number
  autoBlacklist: boolean
  autoRefresh: boolean
  refreshInterval: number // hours
  refreshOnStartup: boolean
  enableGeoIP: boolean
  geoIPDatabase: GeoIPDatabase
  preferredRegions: string
  // subToken is the subscription token that gates the public /api/sub feed. It
  // is echoed only to an admin caller; empty means "not configured" (the feed
  // fail-closes with 401). ApplySettings ignores an empty value, so a form that
  // loaded a blanked token cannot wipe it.
  subToken?: string
  entryAPIKeys?: APIKeyConfig[]
  entryRules?: RuleConfig[]
}

// Distribute mode — node distribution via API
export type RunMode = 'proxy' | 'distributor'

export interface DistributeParams {
  selection_id?: string
  name_template?: string
  scenario?: string
  unique_exit_ip?: boolean
  unknown_exit_ip?: 'exclude' | 'include'
  probe_view?: string
  count?: number
  strategy?: string
  country?: string
  tier?: string
  format?: string
  anonymity?: string
  source?: string
  sourceId?: string
}

export interface DistributeResult {
  returned?: number
  uniqueExitIPs?: number
  unknownExitIPs?: number
  healthView?: string
  nodes: ProxyNode[]
  total: number
}

export interface DistributeRefreshResult {
  nodes: ProxyNode[]
  refreshed: number
  errors?: { id: string; error: string }[]
}

export interface DistributeStats {
  scenarios?: string[]
  totalAvailable: number
  byCountry: Record<string, number>
  byTier: Record<string, number>
  byProtocol: Record<string, number>
}

// Paginated list response (contract: lists that paginate use { items, total }).
export interface Paginated<T> {
  items: T[]
  total: number
}

// Log entry from /api/logs
export interface LogEntry {
  proxy_id?: string; client_id?: string; target?: string; stage?: string; connection_id?: string
  id: string | number
  time: string
  level: LogLevel
  message: string
}

// Import parse result
export interface ImportParseResult {
  existing?: number
  preview?: { id: string; host: string; port: number; scheme: string; name: string; existing: boolean }[]
  detectedFormat?: string
  valid: number
  invalid: number
  duplicate: number
  errors: { line: number; content: string; reason: string }[]
}

export interface ImportResult {
  existing?: number
	batchID: string
	nodeIDs: string[]
  imported: number
  valid: number
  invalid: number
  duplicate: number
}

// Health check job
export interface ActiveCheck {
  job_id?: string
  done: number
  total: number
  healthy: number
  unhealthy: number
}

// Diagnostics distributions
export interface ErrorDistribution {
  type: string
  count: number
}

export interface LatencyDistribution {
  range: string
  count: number
}

// Groups
export interface CountryTierGroup {
  country?: string
  countryCode?: string
  tier?: string
  count: number
}

export interface RegionGroup {
  region?: string
  count: number
  healthy: number
}

export interface SubGroup {
  name: string
  type?: string
  count: number
}

export interface SubStats {
  total: number
  byCountry: Record<string, number>
  byTier: Record<string, number>
  byScheme: Record<string, number>
}

export interface SubMeta {
  scenarios?: string[]
  clashUrl: string
  v2rayUrl?: string
  plainUrl: string
  surgeUrl?: string
  quantumultUrl?: string
  loonUrl?: string
  groups: SubGroup[]
  stats?: SubStats
  // Only an administrator session receives the shared subscription token.
  subToken?: string
}

// System
export interface SystemHealth {
  ok: boolean
  version?: string
  uptime_s?: number
  listener?: { http: boolean; socks: boolean; mixed_ports?: number[]; profiles?: { name: string; bind_address: string; ports: number[] }[] }
  // Dual-mode indicators returned by /api/health. All optional so the type
  // stays backward-compatible with older backends that only sent ok/version.
  mode?: 'proxy' | 'distributor'
  ready?: boolean
  draining?: boolean
}

export interface VersionInfo {
  version: string
  build?: string
  goVersion?: string
}

// --- RBAC / 2FA (users surface) --------------------------------------------
//
// Managed user as returned by GET /api/users and POST /api/users. Secrets
// (password hash, TOTP secret, backup codes) are deliberately omitted — the
// backend never serializes them. See internal/api/users.go userDTO.
export type UserRole = 'admin' | 'operator' | 'viewer'

export interface ManagedUser {
  id: string
  username: string
  role: UserRole | string
  totpEnabled: boolean
  disabled: boolean
  createdAt: string
}

// POST /api/auth/login can take one of two shapes depending on whether the
// caller's account has 2FA enabled:
//   - immediate success: { token, expires_at }
//   - 2FA challenge:     { requires_2fa: true, challenge_token }
// The client discriminates on `requires_2fa`. The legacy password-only path
// (no username) always returns the immediate-success shape.
export interface LoginResponse {
  token?: string
  expires_at?: string
  requires_2fa?: boolean
  challenge_token?: string
}

// Phase-1 enable-2fa response: the raw TOTP secret + an otpauth:// URI the
// frontend renders as a QR for the user to import into their authenticator.
export interface Enable2FASecretResponse {
  secret: string
  otpauth_uri: string
}

// Phase-2 enable-2fa response: the one-time backup codes, returned in
// plaintext exactly once. The backend stores bcrypt hashes only.
export interface Enable2FAConfirmResponse {
  ok: true
  backup_codes: string[]
}

// WebSocket event payloads (contract section 6)
export interface WSCheckProgress {
  skipped?: number
  persisted?: number
  done: number
  total: number
  healthy: number
  unhealthy: number
  job_id?: string
}
export interface WSCheckDone extends WSCheckProgress {
  duration_ms?: number
  err?: string
}

export interface CheckJobStatus extends WSCheckDone {
  job_id: string
  running: boolean
}
export interface WSLogEvent {
  level: LogLevel
  message: string
  timestamp: string
}
export interface WSTrafficEvent {
  upload: number
  download: number
  currentUploadSpeed?: number
  currentDownloadSpeed?: number
  ts?: string
}
export interface WSNodeEvent {
  nodeId: string
  nodeName?: string
  status: NodeStatus
  message?: string
  timestamp: string
}
export interface WSFetchDone {
  source: string
  sourceId?: string
  count: number
  job_id?: string
  err?: string
}
export interface WSFetchStart {
  source?: string
  sourceId?: string
  count?: number
  job_id?: string
  total?: number
}
export interface WSFetchError {
  source: string
  sourceId?: string
  job_id?: string
  err: string
}

export type WSEvent =
  | { type: 'check.progress'; payload: WSCheckProgress }
  | { type: 'check.done'; payload: WSCheckDone }
  | { type: 'log'; payload: WSLogEvent }
  | { type: 'traffic'; payload: WSTrafficEvent }
  | { type: 'node.event'; payload: WSNodeEvent }
  | { type: 'fetch.start'; payload: WSFetchStart }
  | { type: 'fetch.done'; payload: WSFetchDone }
  | { type: 'fetch.error'; payload: WSFetchError }
  | { type: string; payload: unknown }
export interface ProbeRun {
  pace?: { processed_per_second: number; estimated_total_s: number; remaining_s: number; freshness_window_s: number; coverage_limited: boolean }
  id: string; agent_id: string; state: 'running' | 'complete' | 'cancelled'
  total: number; done: number; healthy: number; unhealthy: number; skipped: number
  started_at: string; finished_at: string
}
export interface ProbeScope { mode: 'all' | 'sources' | 'nodes'; ids: string[] }
export interface ProbeAgent {
  scope?: ProbeScope
  scenarios?: ScenarioTemplate[] | null
  cleanup_protection?: string
  cleanup_grace_until?: string
  enabled_since?: string
  check_targets?: ProbeTarget[] | null
  id: string; name: string; region: string; expected_ip: string; source_ip: string; peer_ip: string
  enabled: boolean; interval_s: number; last_seen: string; status: 'online' | 'offline' | 'disabled'; run?: ProbeRun
  controller: string; source_ip_urls: string[] | null; targets: string[] | null; echo_urls: string[] | null
  timeout_s: number; concurrency: number
}
export type ProbeSettings = Pick<ProbeAgent, 'name' | 'region' | 'expected_ip' | 'enabled' | 'interval_s' | 'controller' | 'source_ip_urls' | 'targets' | 'check_targets' | 'echo_urls' | 'timeout_s' | 'concurrency' | 'scenarios' | 'scope'>
export interface ProbeDeployment { controller: string; id: string; token: string; source_ip_urls?: string[] }
export interface ProbeResult {
  scenarios?: ScenarioResult[]
  observation?: ProbeObservation
  stale_reason?: string
  parameters?: { targets: string[]; check_targets?: ProbeTarget[]; echo_urls: string[]; timeout_s?: number; concurrency?: number }
  node_id: string; config_hash: string; agent_id: string; run_id: string; name: string; protocol: string
  source_ip: string; egress_ip: string; state: 'healthy' | 'unavailable' | 'pending' | 'skipped' | 'stale'
  alive: boolean; latency_ms: number; error: string; skipped?: string; checked_at: string; expires_at: string
}
export interface ProbeMatrix {
  coverage?: Record<string, ProbeCoverage>
  agents: ProbeAgent[]
  items: { node_id: string; name: string; protocol: string; results: Record<string, ProbeResult> }[]
  total: number
}

export interface ProbeCoverage {
  total: number; healthy: number; unavailable: number; pending: number; stale: number; skipped: number
}

export interface ScenarioTemplate { name: string; url: string; kind: "http" | "request_echo"; successStatus: number; successText: string; regionBlockedText: string; timeoutSeconds: number; ttlSeconds: number }
export interface ScenarioResult { template: ScenarioTemplate; state: string; statusCode: number; durationMs: number; checkedAt: string; expiresAt: string; error?: string; anonymity?: string }

export interface AlertSettings {
  enabled: boolean
  url: string
  rules: { name: string; kind: 'pool_low' | 'source_failures' | 'probe_offline'; objectId: string; country: string; tag: string; threshold: number; forSeconds: number }[]
}
export interface AlertDelivery {
  event: { id: string; rule: string; kind: string; objectId?: string; state: 'firing' | 'resolved'; value: number; at: string }
  attempts: number
  state: 'pending' | 'retrying' | 'delivered' | 'failed'
  error?: string
  next: string
}

export interface ProxyRequestResult {
  status: number
  headers: Record<string, string[]>
  body: string
  truncated: boolean
  binary: boolean
  error?: string
  timings: Record<string, number>
  certificate?: { subject: string; issuer: string; expires: string; protocol: string }
}

export interface EngineSettings { enabled: boolean; path: string; xrayPath?: string; maxProcesses: number; batchSize: number }

export interface SelectionSpec {
 version: 1
 capability?: string; sources?: string[]; tiers?: string[]
 countries?: string[]; regions?: string[]; protocols?: string[]; qualityTypes?: string[]; sourceIds?: string[]; tags?: string[]; scenarios?: string[]; statuses?: string[]
 minQuality?: number; maxLatency?: number; search?: string; probeView?: string; retained?: boolean
}
export interface SelectionRecord { id: string; name: string; kind: 'view' | 'group'; owner: string; version: number; spec: SelectionSpec; updatedAt?: string }
export interface NodeAggregate { key: string; nodes: number; healthy: number; uniqueExits: number; sources: Record<string, number>; types: Record<string, number> }

export interface SubscriptionGrant { id: string; name: string; clientId?: string; groupId?: string; spec: SelectionSpec; format: string; limit: number; nameTemplate?: string; updateHours: number; expiresAt: string | null; disabled: boolean; version: number; createdAt: string }
export interface SubscriptionAudit { at: string; ip: string; userAgent: string; nodes: number; status: number }

export interface LiveConnection { id: string; profile: string; clientId: string; clientName: string; peer: string; target: string; rule: string; action: string; nodeId: string; nodeName: string; exitIp: string; stage: string; attempts: number; upload: number; download: number; uploadRate: number; downloadRate: number; startedAt: string }

export interface DryRunResult {
 stages?: {name:string;remaining:number}[]; target: string; profile: string; clientName: string; rule: string; action: string; strategy: string; candidates: number; nodeId: string; nodeName: string; exitIp: string; leaseHit: boolean; reasons: string[] }

export interface ProxySession { id: string; profile: string; nodeId: string; exitIp: string; generation: number; expiresAt: string; session: string; country: string; quality: string }
export interface FeedbackReceipt { id: string; nodeId: string; target: string; expiresAt: string }

export interface ClientPolicy { disabled: boolean; expiresAt?: string; operations?: string[]; selection: SelectionSpec; groupId?: string; blockedDomains?: string[]; maxConnections: number; maxNetworkConnections: number; quotaBytes?: number; periodStart?: string; periodDays: number; bytesPerSecond: number }
export interface ManagedClient { id: string; name: string; fingerprint: string; legacy: boolean; policy: ClientPolicy | null }
export interface ClientUsage { clientId: string; periodStart: string; periodEnd?: string; upload: number; download: number; reserved: number; quota: number | null }
