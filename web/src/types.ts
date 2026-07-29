export interface Proxy {
  id?: string
  host: string
  port: number
  scheme: string
  country?: string
  country_name?: string
  alive?: boolean
  latency_ms?: number
  speed_kbps?: number
  anonymity?: string
  last_check?: string
  last_seen?: string
  source?: string
  tags?: string[]
  username?: string
  password?: string
}

export type Tier = 'ultrafast' | 'fast' | 'medium' | 'slow' | 'auto'

export interface Group {
  country: string
  tier: Tier | string
  count: number
  proxies?: Proxy[]
}

export interface Stats {
  total?: number
  alive?: number
  by_country?: Record<string, number>
  by_tier?: Record<string, number>
  by_scheme?: Record<string, number>
}

export interface ProxyListResponse {
  items?: Proxy[]
  total?: number
}

export interface CheckResponse {
  job_id?: string
}

export type SourceConfig = {
  name: string
  enabled?: boolean
  interval?: string
  [k: string]: unknown
}

export interface AppConfig {
  sources?: SourceConfig[]
  scheduler?: {
    fetch_interval?: string
    check_interval?: string
    [k: string]: unknown
  }
  checker?: {
    concurrency?: number
    timeout?: string
    [k: string]: unknown
  }
  [k: string]: unknown
}

export interface CheckProgress {
  done: number
  total: number
  alive: number
}

export type WSMessage =
  | { type: 'check.progress'; done: number; total: number; alive: number }
  | { type: string; [k: string]: unknown }
