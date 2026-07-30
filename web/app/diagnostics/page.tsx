'use client'

import { useState, useEffect, useMemo, useCallback } from 'react'
import { AppShell } from '@/components/app-shell'
import { cn } from '@/lib/utils'
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  ResponsiveContainer,
  XAxis,
  YAxis,
  Tooltip,
  Cell,
} from 'recharts'
import {
  mockNodes,
  mockHealthEvents,
  errorDistribution,
  generateTrafficData,
  formatBytes,
  formatSpeed,
  formatRelativeTime,
} from '@/lib/mock-data'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Progress } from '@/components/ui/progress'
import { toast } from 'sonner'
import {
  ArrowUpRight,
  ArrowDownRight,
  Activity,
  CheckCircle,
  XCircle,
  AlertCircle,
  Wifi,
  WifiOff,
  RefreshCw,
  Terminal,
  Download,
  Search,
  Filter,
  Play,
  Pause,
  Trash2,
  Loader2,
  Zap,
  Clock,
  AlertTriangle,
} from 'lucide-react'

// Generate real-time traffic values
function useRealtimeTraffic() {
  const [traffic, setTraffic] = useState({
    upload: 45.6e6,
    download: 182.3e6,
  })

  useEffect(() => {
    const interval = setInterval(() => {
      setTraffic({
        upload: (40 + Math.random() * 20) * 1e6,
        download: (150 + Math.random() * 80) * 1e6,
      })
    }, 2000)
    return () => clearInterval(interval)
  }, [])

  return traffic
}

// Event log types
interface LogEvent {
  id: number
  time: string
  timestamp: Date
  level: 'info' | 'warn' | 'error'
  message: string
}

// Initial event log
const initialEventLog: LogEvent[] = [
  { id: 1, time: '10:32:45', timestamp: new Date(), level: 'info', message: 'Health check completed for 12 nodes' },
  { id: 2, time: '10:32:30', timestamp: new Date(), level: 'error', message: 'Node London-UK-02: Connection refused' },
  { id: 3, time: '10:32:15', timestamp: new Date(), level: 'warn', message: 'Node LA-US-03: High latency detected (180ms)' },
  { id: 4, time: '10:32:00', timestamp: new Date(), level: 'info', message: 'Source Premium Asia refreshed successfully' },
  { id: 5, time: '10:31:45', timestamp: new Date(), level: 'error', message: 'Node Taiwan-TW-02: Blacklisted due to failures' },
  { id: 6, time: '10:31:30', timestamp: new Date(), level: 'info', message: 'Pool reload completed' },
  { id: 7, time: '10:31:15', timestamp: new Date(), level: 'info', message: 'Connection established: 192.168.1.50:8080' },
  { id: 8, time: '10:31:00', timestamp: new Date(), level: 'warn', message: 'Source US Pool: Refresh timeout, retrying...' },
  { id: 9, time: '10:30:45', timestamp: new Date(), level: 'info', message: 'Node Singapore-SG-01: Recovered, now healthy' },
  { id: 10, time: '10:30:30', timestamp: new Date(), level: 'info', message: 'System startup complete' },
]

const levelStyles = {
  info: 'text-muted-foreground',
  warn: 'text-status-pending',
  error: 'text-status-unavailable',
}

const levelBadgeStyles = {
  info: 'bg-muted text-muted-foreground',
  warn: 'bg-status-pending/10 text-status-pending',
  error: 'bg-status-unavailable/10 text-status-unavailable',
}

export default function DiagnosticsPage() {
  const traffic = useRealtimeTraffic()
  const [isConnected, setIsConnected] = useState(true)
  const [isReconnecting, setIsReconnecting] = useState(false)
  
  // Health check state
  const [isRunningHealthCheck, setIsRunningHealthCheck] = useState(false)
  const [healthCheckProgress, setHealthCheckProgress] = useState(0)
  const [showHealthCheckDialog, setShowHealthCheckDialog] = useState(false)
  const [healthCheckResults, setHealthCheckResults] = useState<{
    total: number
    healthy: number
    unhealthy: number
    checked: number
  } | null>(null)

  // Event log state
  const [eventLog, setEventLog] = useState<LogEvent[]>(initialEventLog)
  const [logFilter, setLogFilter] = useState<'all' | 'info' | 'warn' | 'error'>('all')
  const [logSearch, setLogSearch] = useState('')
  const [isLogPaused, setIsLogPaused] = useState(false)
  const [nextLogId, setNextLogId] = useState(11)

  const trafficData = useMemo(() => generateTrafficData(), [])

  const totalRequests = mockNodes.reduce((acc, n) => acc + n.successCount + n.failureCount, 0)
  const successfulRequests = mockNodes.reduce((acc, n) => acc + n.successCount, 0)
  const successRate = Math.round((successfulRequests / totalRequests) * 100)

  // Problematic nodes (highest failure rate)
  const problematicNodes = useMemo(() => 
    [...mockNodes]
      .map((n) => ({
        ...n,
        failureRate: n.failureCount / (n.successCount + n.failureCount),
      }))
      .sort((a, b) => b.failureRate - a.failureRate)
      .slice(0, 5),
    []
  )

  // Top traffic nodes
  const topTrafficNodes = useMemo(() =>
    [...mockNodes]
      .sort((a, b) => b.downloadTotal - a.downloadTotal)
      .slice(0, 5),
    []
  )

  // Filtered event log
  const filteredEventLog = useMemo(() => {
    return eventLog.filter(event => {
      if (logFilter !== 'all' && event.level !== logFilter) return false
      if (logSearch && !event.message.toLowerCase().includes(logSearch.toLowerCase())) return false
      return true
    })
  }, [eventLog, logFilter, logSearch])

  // Simulate real-time log entries
  useEffect(() => {
    if (isLogPaused) return

    const messages = [
      { level: 'info' as const, message: 'Health check ping sent to node pool' },
      { level: 'info' as const, message: 'Connection keepalive: 192.168.1.50:8080' },
      { level: 'warn' as const, message: 'Node latency spike detected: Tokyo-JP-01 (95ms)' },
      { level: 'info' as const, message: 'Traffic stats updated' },
      { level: 'error' as const, message: 'Node connection timeout: Frankfurt-DE-01' },
      { level: 'info' as const, message: 'Pool rotation completed' },
    ]

    const interval = setInterval(() => {
      const randomMsg = messages[Math.floor(Math.random() * messages.length)]
      const now = new Date()
      const time = now.toLocaleTimeString('en-US', { hour12: false })
      
      setEventLog(prev => [{
        id: nextLogId,
        time,
        timestamp: now,
        level: randomMsg.level,
        message: randomMsg.message,
      }, ...prev.slice(0, 99)])
      
      setNextLogId(prev => prev + 1)
    }, 5000)

    return () => clearInterval(interval)
  }, [isLogPaused, nextLogId])

  // Handle reconnection
  const handleReconnect = async () => {
    setIsReconnecting(true)
    
    await new Promise(resolve => setTimeout(resolve, 2000))
    
    const success = Math.random() > 0.3
    
    if (success) {
      setIsConnected(true)
      toast.success('Connection restored', {
        description: 'Successfully reconnected to the proxy pool',
      })
    } else {
      toast.error('Connection failed', {
        description: 'Unable to connect. Please check your network.',
      })
    }
    
    setIsReconnecting(false)
  }

  // Handle health check
  const handleHealthCheck = async () => {
    setShowHealthCheckDialog(true)
    setIsRunningHealthCheck(true)
    setHealthCheckProgress(0)
    setHealthCheckResults({
      total: mockNodes.length,
      healthy: 0,
      unhealthy: 0,
      checked: 0,
    })

    // Simulate health check progress
    const totalNodes = mockNodes.length
    let checked = 0
    let healthy = 0
    let unhealthy = 0

    const interval = setInterval(() => {
      checked++
      const isHealthy = Math.random() > 0.2
      if (isHealthy) healthy++
      else unhealthy++

      setHealthCheckProgress((checked / totalNodes) * 100)
      setHealthCheckResults({
        total: totalNodes,
        healthy,
        unhealthy,
        checked,
      })

      // Add log entry
      const nodeName = mockNodes[checked - 1]?.name || `Node-${checked}`
      setEventLog(prev => [{
        id: nextLogId + checked,
        time: new Date().toLocaleTimeString('en-US', { hour12: false }),
        timestamp: new Date(),
        level: isHealthy ? 'info' : 'warn',
        message: `Health check: ${nodeName} - ${isHealthy ? 'Healthy' : 'Unhealthy'}`,
      }, ...prev.slice(0, 99)])

      if (checked >= totalNodes) {
        clearInterval(interval)
        setIsRunningHealthCheck(false)
        setNextLogId(prev => prev + totalNodes + 1)
        
        toast.success('Health check complete', {
          description: `${healthy}/${totalNodes} nodes healthy`,
        })
      }
    }, 150)
  }

  // Export logs
  const handleExportLogs = useCallback(() => {
    const logText = filteredEventLog
      .map(e => `[${e.time}] [${e.level.toUpperCase()}] ${e.message}`)
      .join('\n')
    
    const blob = new Blob([logText], { type: 'text/plain' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `diagnostics-log-${new Date().toISOString().split('T')[0]}.txt`
    a.click()
    URL.revokeObjectURL(url)
    
    toast.success('Logs exported', {
      description: `${filteredEventLog.length} entries exported`,
    })
  }, [filteredEventLog])

  // Clear logs
  const handleClearLogs = () => {
    setEventLog([])
    toast.success('Logs cleared')
  }

  // Simulate disconnect for testing
  const simulateDisconnect = () => {
    setIsConnected(false)
    toast.error('Connection lost', {
      description: 'Proxy pool connection interrupted',
    })
  }

  return (
    <AppShell title="Diagnostics" subtitle="System health and debugging">
      <div className="space-y-6 animate-fade-in">
        {/* Connection warning banner */}
        {!isConnected && (
          <div className="flex items-center justify-between rounded-2xl border border-status-unavailable/30 bg-status-unavailable/5 px-5 py-4 animate-slide-up">
            <div className="flex items-center gap-3">
              <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-status-unavailable/10">
                <WifiOff className="h-5 w-5 text-status-unavailable" />
              </div>
              <div>
                <p className="text-sm font-medium text-foreground">Connection Lost</p>
                <p className="text-xs text-muted-foreground">
                  Unable to connect to proxy pool. Check your network settings.
                </p>
              </div>
            </div>
            <Button
              onClick={handleReconnect}
              disabled={isReconnecting}
              className="gap-2"
            >
              {isReconnecting ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <RefreshCw className="h-4 w-4" />
              )}
              {isReconnecting ? 'Reconnecting...' : 'Reconnect'}
            </Button>
          </div>
        )}

        {/* Real-time traffic panel */}
        <div className="grid grid-cols-4 gap-4">
          {/* Upload */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-2 text-muted-foreground">
                <ArrowUpRight className="h-4 w-4" />
                <span className="text-sm">Upload</span>
              </div>
              <span className="h-2 w-2 rounded-full bg-primary animate-pulse" />
            </div>
            <p className="mt-3 text-3xl font-bold tabular-nums text-foreground">
              {formatSpeed(traffic.upload)}
            </p>
          </div>

          {/* Download */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-2 text-muted-foreground">
                <ArrowDownRight className="h-4 w-4" />
                <span className="text-sm">Download</span>
              </div>
              <span className="h-2 w-2 rounded-full bg-status-healthy animate-pulse" />
            </div>
            <p className="mt-3 text-3xl font-bold tabular-nums text-foreground">
              {formatSpeed(traffic.download)}
            </p>
          </div>

          {/* Success Rate */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="flex items-center gap-2 text-muted-foreground">
              <Activity className="h-4 w-4" />
              <span className="text-sm">Success Rate</span>
            </div>
            <p
              className={cn(
                'mt-3 text-3xl font-bold tabular-nums',
                successRate >= 90
                  ? 'text-status-healthy'
                  : successRate >= 70
                    ? 'text-status-pending'
                    : 'text-status-unavailable'
              )}
            >
              {successRate}%
            </p>
          </div>

          {/* Connection Status */}
          <div 
            className="rounded-2xl border border-border bg-card p-5 cursor-pointer transition-colors hover:bg-muted/30"
            onClick={isConnected ? simulateDisconnect : handleReconnect}
          >
            <div className="flex items-center gap-2 text-muted-foreground">
              {isConnected ? (
                <Wifi className="h-4 w-4" />
              ) : (
                <WifiOff className="h-4 w-4" />
              )}
              <span className="text-sm">Connection</span>
            </div>
            <div className="mt-3 flex items-center gap-2">
              <span
                className={cn(
                  'h-2.5 w-2.5 rounded-full',
                  isConnected ? 'bg-status-healthy' : 'bg-status-unavailable',
                  isReconnecting && 'animate-pulse'
                )}
              />
              <span
                className={cn(
                  'text-lg font-semibold',
                  isConnected ? 'text-status-healthy' : 'text-status-unavailable'
                )}
              >
                {isReconnecting ? 'Reconnecting...' : isConnected ? 'Connected' : 'Disconnected'}
              </span>
            </div>
          </div>
        </div>

        {/* Quick actions */}
        <div className="flex items-center gap-3">
          <Button 
            onClick={handleHealthCheck} 
            disabled={isRunningHealthCheck}
            className="gap-2"
          >
            {isRunningHealthCheck ? (
              <Loader2 className="h-4 w-4 animate-spin" />
            ) : (
              <Zap className="h-4 w-4" />
            )}
            Run Health Check
          </Button>
          <Button variant="outline" onClick={handleExportLogs} className="gap-2">
            <Download className="h-4 w-4" />
            Export Logs
          </Button>
        </div>

        {/* Charts row */}
        <div className="grid grid-cols-2 gap-6">
          {/* Traffic trend */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="mb-4">
              <h3 className="text-sm font-medium text-foreground">Traffic Trend</h3>
              <p className="text-xs text-muted-foreground">Last 24 hours</p>
            </div>
            <div className="h-[200px]">
              <ResponsiveContainer width="100%" height="100%">
                <AreaChart
                  data={trafficData.map((d) => ({
                    ...d,
                    time: new Date(d.timestamp).toLocaleTimeString('en-US', {
                      hour: '2-digit',
                      minute: '2-digit',
                      hour12: false,
                    }),
                  }))}
                >
                  <defs>
                    <linearGradient id="diagUpload" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stopColor="oklch(0.7 0.15 260)" stopOpacity={0.3} />
                      <stop offset="100%" stopColor="oklch(0.7 0.15 260)" stopOpacity={0} />
                    </linearGradient>
                    <linearGradient id="diagDownload" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stopColor="oklch(0.7 0.18 145)" stopOpacity={0.3} />
                      <stop offset="100%" stopColor="oklch(0.7 0.18 145)" stopOpacity={0} />
                    </linearGradient>
                  </defs>
                  <XAxis
                    dataKey="time"
                    axisLine={false}
                    tickLine={false}
                    tick={{ fontSize: 10, fill: 'oklch(0.6 0 0)' }}
                    interval="preserveStartEnd"
                  />
                  <YAxis
                    axisLine={false}
                    tickLine={false}
                    tick={{ fontSize: 10, fill: 'oklch(0.6 0 0)' }}
                    tickFormatter={(v) => formatBytes(v).split(' ')[0]}
                    width={40}
                  />
                  <Tooltip
                    content={({ active, payload, label }) => {
                      if (!active || !payload) return null
                      return (
                        <div className="rounded-lg border border-border bg-popover px-3 py-2 shadow-lg">
                          <p className="text-xs font-medium text-foreground">{label}</p>
                          {payload.map((e, i) => (
                            <p key={i} className="text-xs text-muted-foreground">
                              {e.name}: {formatBytes(e.value as number)}
                            </p>
                          ))}
                        </div>
                      )
                    }}
                  />
                  <Area
                    type="monotone"
                    dataKey="upload"
                    name="Upload"
                    stroke="oklch(0.7 0.15 260)"
                    strokeWidth={2}
                    fill="url(#diagUpload)"
                  />
                  <Area
                    type="monotone"
                    dataKey="download"
                    name="Download"
                    stroke="oklch(0.7 0.18 145)"
                    strokeWidth={2}
                    fill="url(#diagDownload)"
                  />
                </AreaChart>
              </ResponsiveContainer>
            </div>
          </div>

          {/* Error distribution */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="mb-4">
              <h3 className="text-sm font-medium text-foreground">Error Distribution</h3>
              <p className="text-xs text-muted-foreground">By error type</p>
            </div>
            <div className="h-[200px]">
              <ResponsiveContainer width="100%" height="100%">
                <BarChart data={errorDistribution} layout="vertical">
                  <XAxis type="number" hide />
                  <YAxis
                    type="category"
                    dataKey="type"
                    axisLine={false}
                    tickLine={false}
                    tick={{ fontSize: 11, fill: 'oklch(0.6 0 0)' }}
                    width={120}
                  />
                  <Tooltip
                    content={({ active, payload }) => {
                      if (!active || !payload?.[0]) return null
                      return (
                        <div className="rounded-lg border border-border bg-popover px-3 py-2 shadow-lg">
                          <p className="text-xs text-foreground">
                            {payload[0].payload.type}: {payload[0].value}
                          </p>
                        </div>
                      )
                    }}
                  />
                  <Bar dataKey="count" radius={[0, 4, 4, 0]} barSize={16}>
                    {errorDistribution.map((_, i) => (
                      <Cell
                        key={i}
                        fill={
                          i === 0
                            ? 'oklch(0.6 0.22 25)'
                            : i === 1
                              ? 'oklch(0.6 0.22 25 / 0.8)'
                              : 'oklch(0.6 0.22 25 / 0.5)'
                        }
                      />
                    ))}
                  </Bar>
                </BarChart>
              </ResponsiveContainer>
            </div>
          </div>
        </div>

        {/* Rankings and logs */}
        <div className="grid grid-cols-3 gap-6">
          {/* Problematic nodes */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="mb-4">
              <h3 className="text-sm font-medium text-foreground">Problematic Nodes</h3>
              <p className="text-xs text-muted-foreground">Highest failure rate</p>
            </div>
            <div className="space-y-2">
              {problematicNodes.map((node, i) => (
                <div
                  key={node.id}
                  className="flex items-center justify-between rounded-lg bg-muted/30 p-3 cursor-pointer transition-colors hover:bg-muted/50"
                  onClick={() => {
                    toast.info(node.name, {
                      description: `${node.failureCount} failures, ${node.successCount} successes`,
                    })
                  }}
                >
                  <div className="flex items-center gap-3">
                    <span className="flex h-6 w-6 items-center justify-center rounded-full bg-status-unavailable/10 text-xs font-medium text-status-unavailable">
                      {i + 1}
                    </span>
                    <div>
                      <p className="text-sm font-medium text-foreground">{node.name}</p>
                      <p className="text-xs text-muted-foreground">
                        {node.failureCount} failures
                      </p>
                    </div>
                  </div>
                  <span className="text-sm font-medium text-status-unavailable">
                    {Math.round(node.failureRate * 100)}%
                  </span>
                </div>
              ))}
            </div>
          </div>

          {/* Top traffic */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="mb-4">
              <h3 className="text-sm font-medium text-foreground">Top Traffic</h3>
              <p className="text-xs text-muted-foreground">By download volume</p>
            </div>
            <div className="space-y-2">
              {topTrafficNodes.map((node, i) => (
                <div
                  key={node.id}
                  className="flex items-center justify-between rounded-lg bg-muted/30 p-3 cursor-pointer transition-colors hover:bg-muted/50"
                  onClick={() => {
                    toast.info(node.name, {
                      description: `Upload: ${formatBytes(node.uploadTotal)}, Download: ${formatBytes(node.downloadTotal)}`,
                    })
                  }}
                >
                  <div className="flex items-center gap-3">
                    <span className="flex h-6 w-6 items-center justify-center rounded-full bg-primary/10 text-xs font-medium text-primary">
                      {i + 1}
                    </span>
                    <div>
                      <p className="text-sm font-medium text-foreground">{node.name}</p>
                      <StatusBadge status={node.status} size="sm" />
                    </div>
                  </div>
                  <span className="text-sm font-medium text-foreground">
                    {formatBytes(node.downloadTotal)}
                  </span>
                </div>
              ))}
            </div>
          </div>

          {/* Event log */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="mb-4 flex items-center justify-between">
              <div>
                <h3 className="text-sm font-medium text-foreground">Event Log</h3>
                <p className="text-xs text-muted-foreground">
                  {filteredEventLog.length} entries {isLogPaused && '(paused)'}
                </p>
              </div>
              <div className="flex items-center gap-1">
                <Button
                  variant="ghost"
                  size="icon"
                  className="h-7 w-7"
                  onClick={() => setIsLogPaused(!isLogPaused)}
                >
                  {isLogPaused ? (
                    <Play className="h-3.5 w-3.5" />
                  ) : (
                    <Pause className="h-3.5 w-3.5" />
                  )}
                </Button>
                <Button
                  variant="ghost"
                  size="icon"
                  className="h-7 w-7"
                  onClick={handleClearLogs}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </Button>
              </div>
            </div>

            {/* Log filters */}
            <div className="mb-3 flex items-center gap-2">
              <div className="relative flex-1">
                <Search className="absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                <Input
                  placeholder="Search..."
                  value={logSearch}
                  onChange={(e) => setLogSearch(e.target.value)}
                  className="h-8 pl-8 text-xs"
                />
              </div>
              <Select value={logFilter} onValueChange={(v) => setLogFilter(v as typeof logFilter)}>
                <SelectTrigger className="h-8 w-[90px] text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">All</SelectItem>
                  <SelectItem value="info">Info</SelectItem>
                  <SelectItem value="warn">Warn</SelectItem>
                  <SelectItem value="error">Error</SelectItem>
                </SelectContent>
              </Select>
            </div>

            <ScrollArea className="h-[240px]">
              <div className="space-y-1.5 font-mono text-xs">
                {filteredEventLog.length === 0 ? (
                  <p className="text-center text-muted-foreground py-4">No log entries</p>
                ) : (
                  filteredEventLog.map((event) => (
                    <div 
                      key={event.id} 
                      className="flex gap-2 rounded px-1.5 py-1 hover:bg-muted/30 transition-colors"
                    >
                      <span className="text-muted-foreground shrink-0">{event.time}</span>
                      <span
                        className={cn(
                          'shrink-0 rounded px-1.5 py-0.5 text-[10px] font-medium uppercase',
                          levelBadgeStyles[event.level]
                        )}
                      >
                        {event.level}
                      </span>
                      <span className="text-foreground truncate">{event.message}</span>
                    </div>
                  ))
                )}
              </div>
            </ScrollArea>
          </div>
        </div>

        {/* Recent health timeline */}
        <div className="rounded-2xl border border-border bg-card p-5">
          <div className="mb-4">
            <h3 className="text-sm font-medium text-foreground">Health Timeline</h3>
            <p className="text-xs text-muted-foreground">Recent health check events</p>
          </div>
          <div className="flex gap-4 overflow-x-auto pb-2">
            {mockHealthEvents.map((event) => (
              <div
                key={event.id}
                className="flex shrink-0 items-start gap-3 rounded-xl border border-border bg-muted/30 p-4 min-w-[280px] cursor-pointer transition-colors hover:bg-muted/50"
                onClick={() => {
                  toast.info(event.nodeName, {
                    description: event.message,
                  })
                }}
              >
                <div
                  className={cn(
                    'flex h-8 w-8 shrink-0 items-center justify-center rounded-lg',
                    event.type === 'healthy' || event.type === 'recovered'
                      ? 'bg-status-healthy/10'
                      : event.type === 'blacklisted'
                        ? 'bg-status-blacklisted/10'
                        : 'bg-status-unavailable/10'
                  )}
                >
                  {event.type === 'healthy' || event.type === 'recovered' ? (
                    <CheckCircle className="h-4 w-4 text-status-healthy" />
                  ) : event.type === 'blacklisted' ? (
                    <AlertCircle className="h-4 w-4 text-status-blacklisted" />
                  ) : (
                    <XCircle className="h-4 w-4 text-status-unavailable" />
                  )}
                </div>
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="text-sm font-medium text-foreground truncate">
                      {event.nodeName}
                    </span>
                    <span className="text-[10px] text-muted-foreground">
                      {formatRelativeTime(event.timestamp)}
                    </span>
                  </div>
                  <p className="mt-1 text-xs text-muted-foreground line-clamp-2">
                    {event.message}
                  </p>
                </div>
              </div>
            ))}
          </div>
        </div>
      </div>

      {/* Health Check Dialog */}
      <Dialog open={showHealthCheckDialog} onOpenChange={setShowHealthCheckDialog}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Health Check</DialogTitle>
            <DialogDescription>
              Running health check on all nodes in the pool
            </DialogDescription>
          </DialogHeader>
          
          <div className="py-4">
            <Progress value={healthCheckProgress} className="h-2" />
            <p className="mt-2 text-sm text-muted-foreground text-center">
              {healthCheckResults?.checked || 0} / {healthCheckResults?.total || 0} nodes checked
            </p>
            
            {healthCheckResults && !isRunningHealthCheck && (
              <div className="mt-4 grid grid-cols-2 gap-4">
                <div className="rounded-lg bg-status-healthy/10 p-4 text-center">
                  <CheckCircle className="h-6 w-6 text-status-healthy mx-auto" />
                  <p className="mt-2 text-2xl font-bold text-status-healthy">
                    {healthCheckResults.healthy}
                  </p>
                  <p className="text-xs text-muted-foreground">Healthy</p>
                </div>
                <div className="rounded-lg bg-status-unavailable/10 p-4 text-center">
                  <AlertTriangle className="h-6 w-6 text-status-unavailable mx-auto" />
                  <p className="mt-2 text-2xl font-bold text-status-unavailable">
                    {healthCheckResults.unhealthy}
                  </p>
                  <p className="text-xs text-muted-foreground">Unhealthy</p>
                </div>
              </div>
            )}
          </div>

          <DialogFooter>
            <Button
              onClick={() => setShowHealthCheckDialog(false)}
              disabled={isRunningHealthCheck}
            >
              {isRunningHealthCheck ? 'Running...' : 'Close'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </AppShell>
  )
}
