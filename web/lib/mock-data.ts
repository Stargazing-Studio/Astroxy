// Mock data for Easy Proxies dashboard

export type NodeStatus = 'healthy' | 'pending' | 'unavailable' | 'blacklisted' | 'disabled'
export type Protocol = 'HTTP' | 'HTTPS' | 'SOCKS5' | 'SS' | 'VMess' | 'Trojan'

export interface ProxyNode {
  id: string
  name: string
  protocol: Protocol
  region: string
  country: string
  countryCode: string
  status: NodeStatus
  latency: number
  activeConnections: number
  successCount: number
  failureCount: number
  source: string
  latestError: string | null
  uploadTotal: number
  downloadTotal: number
  lastSuccessAt: string | null
  lastFailureAt: string | null
  createdAt: string
}

export interface Source {
  id: string
  name: string
  url: string
  type: 'subscription' | 'manual'
  status: 'active' | 'error' | 'refreshing'
  lastRefresh: string
  nextRefresh: string
  nodeCount: number
  quality: 'excellent' | 'good' | 'fair' | 'poor'
  lastError: string | null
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
  type: 'healthy' | 'unhealthy' | 'recovered' | 'blacklisted'
  timestamp: string
  message: string
}

// Generate mock nodes
export const mockNodes: ProxyNode[] = [
  {
    id: '1',
    name: 'Tokyo-JP-01',
    protocol: 'VMess',
    region: 'Asia Pacific',
    country: 'Japan',
    countryCode: 'JP',
    status: 'healthy',
    latency: 45,
    activeConnections: 12,
    successCount: 15823,
    failureCount: 23,
    source: 'Premium Asia',
    latestError: null,
    uploadTotal: 2.5e9,
    downloadTotal: 12.3e9,
    lastSuccessAt: '2024-01-15T10:32:00Z',
    lastFailureAt: '2024-01-14T08:15:00Z',
    createdAt: '2024-01-01T00:00:00Z',
  },
  {
    id: '2',
    name: 'Seoul-KR-02',
    protocol: 'Trojan',
    region: 'Asia Pacific',
    country: 'South Korea',
    countryCode: 'KR',
    status: 'healthy',
    latency: 52,
    activeConnections: 8,
    successCount: 12456,
    failureCount: 45,
    source: 'Premium Asia',
    latestError: null,
    uploadTotal: 1.8e9,
    downloadTotal: 8.9e9,
    lastSuccessAt: '2024-01-15T10:31:00Z',
    lastFailureAt: '2024-01-13T12:45:00Z',
    createdAt: '2024-01-01T00:00:00Z',
  },
  {
    id: '3',
    name: 'Singapore-SG-01',
    protocol: 'SS',
    region: 'Asia Pacific',
    country: 'Singapore',
    countryCode: 'SG',
    status: 'healthy',
    latency: 38,
    activeConnections: 15,
    successCount: 18932,
    failureCount: 12,
    source: 'Premium Asia',
    latestError: null,
    uploadTotal: 3.2e9,
    downloadTotal: 15.6e9,
    lastSuccessAt: '2024-01-15T10:32:30Z',
    lastFailureAt: '2024-01-12T06:30:00Z',
    createdAt: '2024-01-01T00:00:00Z',
  },
  {
    id: '4',
    name: 'LA-US-03',
    protocol: 'VMess',
    region: 'North America',
    country: 'United States',
    countryCode: 'US',
    status: 'pending',
    latency: 180,
    activeConnections: 3,
    successCount: 5678,
    failureCount: 234,
    source: 'US Pool',
    latestError: 'Connection timeout',
    uploadTotal: 0.8e9,
    downloadTotal: 4.2e9,
    lastSuccessAt: '2024-01-15T10:28:00Z',
    lastFailureAt: '2024-01-15T10:30:00Z',
    createdAt: '2024-01-02T00:00:00Z',
  },
  {
    id: '5',
    name: 'Frankfurt-DE-01',
    protocol: 'Trojan',
    region: 'Europe',
    country: 'Germany',
    countryCode: 'DE',
    status: 'healthy',
    latency: 120,
    activeConnections: 6,
    successCount: 9876,
    failureCount: 67,
    source: 'EU Premium',
    latestError: null,
    uploadTotal: 1.5e9,
    downloadTotal: 7.8e9,
    lastSuccessAt: '2024-01-15T10:31:45Z',
    lastFailureAt: '2024-01-14T15:20:00Z',
    createdAt: '2024-01-01T00:00:00Z',
  },
  {
    id: '6',
    name: 'London-UK-02',
    protocol: 'HTTPS',
    region: 'Europe',
    country: 'United Kingdom',
    countryCode: 'GB',
    status: 'unavailable',
    latency: 0,
    activeConnections: 0,
    successCount: 7654,
    failureCount: 456,
    source: 'EU Premium',
    latestError: 'Connection refused',
    uploadTotal: 1.2e9,
    downloadTotal: 6.1e9,
    lastSuccessAt: '2024-01-14T22:15:00Z',
    lastFailureAt: '2024-01-15T10:32:00Z',
    createdAt: '2024-01-01T00:00:00Z',
  },
  {
    id: '7',
    name: 'HongKong-HK-01',
    protocol: 'VMess',
    region: 'Asia Pacific',
    country: 'Hong Kong',
    countryCode: 'HK',
    status: 'healthy',
    latency: 35,
    activeConnections: 18,
    successCount: 21345,
    failureCount: 34,
    source: 'Premium Asia',
    latestError: null,
    uploadTotal: 4.1e9,
    downloadTotal: 19.8e9,
    lastSuccessAt: '2024-01-15T10:32:45Z',
    lastFailureAt: '2024-01-13T09:00:00Z',
    createdAt: '2024-01-01T00:00:00Z',
  },
  {
    id: '8',
    name: 'Taiwan-TW-02',
    protocol: 'SS',
    region: 'Asia Pacific',
    country: 'Taiwan',
    countryCode: 'TW',
    status: 'blacklisted',
    latency: 0,
    activeConnections: 0,
    successCount: 3456,
    failureCount: 1234,
    source: 'Premium Asia',
    latestError: 'Multiple consecutive failures',
    uploadTotal: 0.5e9,
    downloadTotal: 2.3e9,
    lastSuccessAt: '2024-01-12T18:00:00Z',
    lastFailureAt: '2024-01-15T10:00:00Z',
    createdAt: '2024-01-01T00:00:00Z',
  },
  {
    id: '9',
    name: 'Sydney-AU-01',
    protocol: 'Trojan',
    region: 'Oceania',
    country: 'Australia',
    countryCode: 'AU',
    status: 'healthy',
    latency: 95,
    activeConnections: 4,
    successCount: 6789,
    failureCount: 89,
    source: 'AU Pool',
    latestError: null,
    uploadTotal: 1.1e9,
    downloadTotal: 5.4e9,
    lastSuccessAt: '2024-01-15T10:30:00Z',
    lastFailureAt: '2024-01-14T11:30:00Z',
    createdAt: '2024-01-03T00:00:00Z',
  },
  {
    id: '10',
    name: 'Mumbai-IN-01',
    protocol: 'VMess',
    region: 'Asia Pacific',
    country: 'India',
    countryCode: 'IN',
    status: 'pending',
    latency: 156,
    activeConnections: 2,
    successCount: 4567,
    failureCount: 345,
    source: 'Asia Backup',
    latestError: 'High latency detected',
    uploadTotal: 0.6e9,
    downloadTotal: 3.1e9,
    lastSuccessAt: '2024-01-15T10:25:00Z',
    lastFailureAt: '2024-01-15T10:31:00Z',
    createdAt: '2024-01-04T00:00:00Z',
  },
  {
    id: '11',
    name: 'Amsterdam-NL-01',
    protocol: 'SOCKS5',
    region: 'Europe',
    country: 'Netherlands',
    countryCode: 'NL',
    status: 'healthy',
    latency: 110,
    activeConnections: 7,
    successCount: 11234,
    failureCount: 56,
    source: 'EU Premium',
    latestError: null,
    uploadTotal: 1.9e9,
    downloadTotal: 9.2e9,
    lastSuccessAt: '2024-01-15T10:32:15Z',
    lastFailureAt: '2024-01-14T08:45:00Z',
    createdAt: '2024-01-01T00:00:00Z',
  },
  {
    id: '12',
    name: 'Toronto-CA-01',
    protocol: 'Trojan',
    region: 'North America',
    country: 'Canada',
    countryCode: 'CA',
    status: 'healthy',
    latency: 165,
    activeConnections: 5,
    successCount: 8765,
    failureCount: 123,
    source: 'US Pool',
    latestError: null,
    uploadTotal: 1.4e9,
    downloadTotal: 7.1e9,
    lastSuccessAt: '2024-01-15T10:31:30Z',
    lastFailureAt: '2024-01-14T14:00:00Z',
    createdAt: '2024-01-02T00:00:00Z',
  },
]

// Generate mock sources
export const mockSources: Source[] = [
  {
    id: '1',
    name: 'Premium Asia',
    url: 'https://sub.example.com/asia-premium',
    type: 'subscription',
    status: 'active',
    lastRefresh: '2024-01-15T10:00:00Z',
    nextRefresh: '2024-01-15T16:00:00Z',
    nodeCount: 24,
    quality: 'excellent',
    lastError: null,
  },
  {
    id: '2',
    name: 'EU Premium',
    url: 'https://sub.example.com/eu-premium',
    type: 'subscription',
    status: 'active',
    lastRefresh: '2024-01-15T09:30:00Z',
    nextRefresh: '2024-01-15T15:30:00Z',
    nodeCount: 18,
    quality: 'good',
    lastError: null,
  },
  {
    id: '3',
    name: 'US Pool',
    url: 'https://sub.example.com/us-pool',
    type: 'subscription',
    status: 'error',
    lastRefresh: '2024-01-15T08:00:00Z',
    nextRefresh: '2024-01-15T14:00:00Z',
    nodeCount: 12,
    quality: 'fair',
    lastError: 'Failed to fetch: timeout',
  },
  {
    id: '4',
    name: 'AU Pool',
    url: 'https://sub.example.com/au-pool',
    type: 'subscription',
    status: 'active',
    lastRefresh: '2024-01-15T10:15:00Z',
    nextRefresh: '2024-01-15T16:15:00Z',
    nodeCount: 6,
    quality: 'good',
    lastError: null,
  },
  {
    id: '5',
    name: 'Asia Backup',
    url: 'https://backup.example.com/asia',
    type: 'subscription',
    status: 'refreshing',
    lastRefresh: '2024-01-15T06:00:00Z',
    nextRefresh: '2024-01-15T12:00:00Z',
    nodeCount: 8,
    quality: 'poor',
    lastError: null,
  },
]

// Generate mock traffic data (last 24 hours)
export const generateTrafficData = (): TrafficData[] => {
  const data: TrafficData[] = []
  const now = new Date()
  for (let i = 24; i >= 0; i--) {
    const timestamp = new Date(now.getTime() - i * 60 * 60 * 1000)
    data.push({
      timestamp: timestamp.toISOString(),
      upload: Math.floor(Math.random() * 50 + 20) * 1e6,
      download: Math.floor(Math.random() * 200 + 100) * 1e6,
    })
  }
  return data
}

// Generate mock health events
export const mockHealthEvents: HealthEvent[] = [
  {
    id: '1',
    nodeId: '6',
    nodeName: 'London-UK-02',
    type: 'unhealthy',
    timestamp: '2024-01-15T10:32:00Z',
    message: 'Node became unavailable: Connection refused',
  },
  {
    id: '2',
    nodeId: '8',
    nodeName: 'Taiwan-TW-02',
    type: 'blacklisted',
    timestamp: '2024-01-15T10:00:00Z',
    message: 'Node blacklisted due to multiple consecutive failures',
  },
  {
    id: '3',
    nodeId: '3',
    nodeName: 'Singapore-SG-01',
    type: 'recovered',
    timestamp: '2024-01-15T09:45:00Z',
    message: 'Node recovered and is now healthy',
  },
  {
    id: '4',
    nodeId: '4',
    nodeName: 'LA-US-03',
    type: 'unhealthy',
    timestamp: '2024-01-15T09:30:00Z',
    message: 'High latency detected: 180ms',
  },
  {
    id: '5',
    nodeId: '7',
    nodeName: 'HongKong-HK-01',
    type: 'healthy',
    timestamp: '2024-01-15T09:00:00Z',
    message: 'Health check passed',
  },
]

// Dashboard stats
export const dashboardStats = {
  totalNodes: mockNodes.length,
  healthyNodes: mockNodes.filter(n => n.status === 'healthy').length,
  blacklistedNodes: mockNodes.filter(n => n.status === 'blacklisted').length,
  pendingNodes: mockNodes.filter(n => n.status === 'pending').length,
  unavailableNodes: mockNodes.filter(n => n.status === 'unavailable').length,
  currentUploadSpeed: 45.6e6, // 45.6 MB/s
  currentDownloadSpeed: 182.3e6, // 182.3 MB/s
  totalUpload: mockNodes.reduce((acc, n) => acc + n.uploadTotal, 0),
  totalDownload: mockNodes.reduce((acc, n) => acc + n.downloadTotal, 0),
}

// Regional distribution
export const regionalDistribution = [
  { region: 'Asia Pacific', count: 7, healthy: 5 },
  { region: 'Europe', count: 3, healthy: 2 },
  { region: 'North America', count: 2, healthy: 1 },
  { region: 'Oceania', count: 1, healthy: 1 },
]

// Error types distribution
export const errorDistribution = [
  { type: 'Connection Timeout', count: 45 },
  { type: 'Connection Refused', count: 23 },
  { type: 'SSL Error', count: 12 },
  { type: 'DNS Resolution', count: 8 },
  { type: 'Other', count: 5 },
]

// Latency distribution
export const latencyDistribution = [
  { range: '0-50ms', count: 4 },
  { range: '50-100ms', count: 3 },
  { range: '100-150ms', count: 2 },
  { range: '150-200ms', count: 2 },
  { range: '200ms+', count: 1 },
]

// Format bytes
export function formatBytes(bytes: number): string {
  if (bytes === 0) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return `${parseFloat((bytes / Math.pow(k, i)).toFixed(1))} ${sizes[i]}`
}

// Format speed
export function formatSpeed(bytesPerSecond: number): string {
  return `${formatBytes(bytesPerSecond)}/s`
}

// Format relative time
export function formatRelativeTime(dateString: string): string {
  const date = new Date(dateString)
  const now = new Date()
  const diffMs = now.getTime() - date.getTime()
  const diffMins = Math.floor(diffMs / 60000)
  const diffHours = Math.floor(diffMs / 3600000)
  const diffDays = Math.floor(diffMs / 86400000)

  if (diffMins < 1) return 'Just now'
  if (diffMins < 60) return `${diffMins}m ago`
  if (diffHours < 24) return `${diffHours}h ago`
  return `${diffDays}d ago`
}
