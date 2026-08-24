'use client'

import { useState, useEffect, useMemo, useCallback, useRef } from 'react'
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
import { api, getWSClient } from '@/lib/api'
import {
  ProxyNode,
  HealthEvent,
  TrafficData,
  ErrorDistribution,
  LatencyDistribution,
  LogEntry,
} from '@/lib/types'
import { formatBytesI18n, formatSpeedI18n, formatRelativeTimeI18n } from '@/lib/format-i18n'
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
  TrendingUp,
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
import { useI18n } from '@/lib/i18n'

// Real-time traffic values, driven by /api/ws "traffic" events (falls back to
// 0 while the entry listener is disabled).
function useRealtimeTraffic() {
  const [traffic, setTraffic] = useState({ upload: 0, download: 0 })

  useEffect(() => {
    let unsub: (() => void) | undefined
    try {
      const ws = getWSClient()
      unsub = ws.onTraffic((p) => {
        setTraffic({ upload: p.upload ?? 0, download: p.download ?? 0 })
      })
    } catch {
      // WS not available (e.g. static export without backend) — stay at 0.
    }
    return () => {
      if (unsub) unsub()
    }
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
  const { t, locale } = useI18n()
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
  // Cleanup handles for the active health-check job (WS unsubs + poll). Held in a
  // ref so the dialog close handler and unmount effect can tear them down without
  // relying on a window-global.
  const checkCleanup = useRef<(() => void) | null>(null)

  // Data from the backend.
  const [nodes, setNodes] = useState<ProxyNode[]>([])
  const [events, setEvents] = useState<HealthEvent[]>([])
  const [trafficData, setTrafficData] = useState<TrafficData[]>([])
  const [errorDist, setErrorDist] = useState<ErrorDistribution[]>([])
  const [latencyDist, setLatencyDist] = useState<LatencyDistribution[]>([])

  // Event log state
  const [eventLog, setEventLog] = useState<LogEvent[]>([])
  const [logFilter, setLogFilter] = useState<'all' | 'info' | 'warn' | 'error'>('all')
  const [logSearch, setLogSearch] = useState('')
  const [isLogPaused, setIsLogPaused] = useState(false)
  const nextLogId = useRef(1)
  const isLogPausedRef = useRef(false)

  // Load diagnostics data once on mount.
  const loadAll = useCallback(async () => {
    const results = await Promise.allSettled([
      api.diagnostics.problematic(100),
      api.events.list(20),
      api.traffic.list(24),
      api.diagnostics.errorDistribution(),
      api.diagnostics.latencyDistribution(),
      api.logs.list({ limit: 100 }),
    ])
    const [n, ev, tr, ed, ld, lg] = results.map((r) =>
      r.status === 'fulfilled' ? r.value : undefined,
    )
    setNodes(n || [])
    setEvents(ev || [])
    setTrafficData(tr || [])
    setErrorDist(ed || [])
    setLatencyDist(ld || [])
    const logItems: LogEntry[] = (lg && 'items' in lg ? lg.items : []) || []
    setEventLog(
      logItems.map((l, i) => ({
        id: i + 1,
        time: l.time,
        level: l.level,
        message: l.message,
        timestamp: new Date(l.time.length <= 8 ? Date.now() : l.time),
      })),
    )
    nextLogId.current = logItems.length + 1
  }, [])

  useEffect(() => {
    loadAll()
  }, [loadAll])

  // Subscribe to live log events over WS and prepend them. Refs keep the
  // subscription stable across renders (nextLogId / pause toggles would
  // otherwise tear down and re-open the socket on every event).
  useEffect(() => {
    let unsub: (() => void) | undefined
    try {
      const ws = getWSClient()
      unsub = ws.onLog((e) => {
        if (isLogPausedRef.current) return
        const id = nextLogId.current
        nextLogId.current += 1
        setEventLog((prev) =>
          [
            {
              id,
              time: e.timestamp ? new Date(e.timestamp).toLocaleTimeString(locale, { hour12: false }) : '',
              timestamp: e.timestamp ? new Date(e.timestamp) : new Date(),
              level: e.level,
              message: e.message,
            },
            ...prev,
          ].slice(0, 100),
        )
      })
    } catch {
      // WS unavailable
    }
    return () => {
      if (unsub) unsub()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [locale])

  // Tear down any in-flight health-check poll / WS subscriptions on unmount.
  useEffect(() => {
    return () => {
      if (checkCleanup.current) {
        checkCleanup.current()
        checkCleanup.current = null
      }
    }
  }, [])

  const totalRequests = nodes.reduce((acc, n) => acc + n.successCount + n.failureCount, 0)
  const successfulRequests = nodes.reduce((acc, n) => acc + n.successCount, 0)
  const successRate = totalRequests > 0 ? Math.round((successfulRequests / totalRequests) * 100) : 0
  const totalForward = nodes.reduce(
    (acc, n) => acc + (n.forwardSuccessCount ?? 0) + (n.forwardFailureCount ?? 0),
    0,
  )
  const successfulForward = nodes.reduce((acc, n) => acc + (n.forwardSuccessCount ?? 0), 0)
  const forwardRate = totalForward > 0 ? Math.round((successfulForward / totalForward) * 100) : null

  // Problematic nodes (highest failure rate) from backend-ranked list.
  const problematicNodes = useMemo(
    () =>
      nodes
        .map((n) => ({
          ...n,
          failureRate:
            n.successCount + n.failureCount > 0
              ? n.failureCount / (n.successCount + n.failureCount)
              : 0,
        }))
        .sort((a, b) => b.failureRate - a.failureRate)
        .slice(0, 5),
    [nodes],
  )

  // Top traffic nodes by download volume.
  const topTrafficNodes = useMemo(
    () => [...nodes].sort((a, b) => (b.downloadTotal ?? 0) - (a.downloadTotal ?? 0)).slice(0, 5),
    [nodes],
  )

  // Filtered event log
  const filteredEventLog = useMemo(() => {
    return eventLog.filter(event => {
      if (logFilter !== 'all' && event.level !== logFilter) return false
      if (logSearch && !event.message.toLowerCase().includes(logSearch.toLowerCase())) return false
      return true
    })
  }, [eventLog, logFilter, logSearch])

  // Handle reconnection (polls the backend health endpoint).
  const handleReconnect = async () => {
    setIsReconnecting(true)
    try {
      await api.system.health()
      setIsConnected(true)
      toast.success(t('diagnostics.connRestored'), {
        description: t('diagnostics.connRestoredDesc'),
      })
    } catch {
      toast.error(t('diagnostics.connFailed'), {
        description: t('diagnostics.connFailedDesc'),
      })
    } finally {
      setIsReconnecting(false)
    }
  }

  // Handle health check: start a backend job and stream progress over WS.
  const handleHealthCheck = async () => {
    setShowHealthCheckDialog(true)
    setIsRunningHealthCheck(true)
    setHealthCheckProgress(0)
    setHealthCheckResults({ total: 0, healthy: 0, unhealthy: 0, checked: 0 })

    let unsubDone: (() => void) | undefined
    let unsubProg: (() => void) | undefined
    let poll: ReturnType<typeof setInterval> | undefined
    const stopWS = () => {
      if (unsubProg) unsubProg()
      if (unsubDone) unsubDone()
      unsubProg = undefined
      unsubDone = undefined
    }
    try {
      const ws = getWSClient()
      unsubProg = ws.onCheckProgress((e) => {
        const total = e.total || 0
        const done = e.done || 0
        setHealthCheckProgress(total > 0 ? (done / total) * 100 : 0)
        setHealthCheckResults({
          total,
          healthy: e.healthy || 0,
          unhealthy: e.unhealthy || 0,
          checked: done,
        })
      })
      unsubDone = ws.onCheckDone((e) => {
        const total = e.total || 0
        setHealthCheckProgress(total > 0 ? (e.done / total) * 100 : 100)
        setHealthCheckResults({
          total,
          healthy: e.healthy || 0,
          unhealthy: e.unhealthy || 0,
          checked: e.done || total,
        })
        setIsRunningHealthCheck(false)
        if (poll) {
          clearInterval(poll)
          poll = undefined
        }
        stopWS()
        toast.success(t('diagnostics.checkComplete'), {
          description: t('diagnostics.checkCompleteDesc', { healthy: e.healthy || 0, total }),
        })
        loadAll()
      })
    } catch {
      // WS unavailable; rely on polling below.
    }

    try {
      await api.check.start()
    } catch (err) {
      setIsRunningHealthCheck(false)
      toast.error(t('diagnostics.checkFailed'), {
        description: err instanceof Error ? err.message : t('common.unknown'),
      })
      stopWS()
      return
    }

    // Fallback poll for active job in case WS events never arrive.
    poll = setInterval(async () => {
      try {
        const active = await api.check.active()
        if (active && 'job_id' in active && active.job_id) {
          const total = active.total || 0
          const done = active.done || 0
          setHealthCheckProgress(total > 0 ? (done / total) * 100 : 0)
          setHealthCheckResults({
            total,
            healthy: active.healthy || 0,
            unhealthy: active.unhealthy || 0,
            checked: done,
          })
          if (done >= total && total > 0) {
            clearInterval(poll)
            poll = undefined
            stopWS()
            setIsRunningHealthCheck(false)
          }
        } else {
          clearInterval(poll)
          poll = undefined
          stopWS()
          setIsRunningHealthCheck(false)
        }
      } catch {
        clearInterval(poll)
        poll = undefined
        stopWS()
        setIsRunningHealthCheck(false)
      }
    }, 2000)

    // Register cleanup so the dialog close handler and unmount effect can tear
    // down the poll + WS subscriptions without a window-global.
    checkCleanup.current = () => {
      if (poll) {
        clearInterval(poll)
        poll = undefined
      }
      stopWS()
    }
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
    
    toast.success(t('diagnostics.logsExported'), {
      description: t('diagnostics.logsExportedDesc', { count: filteredEventLog.length }),
    })
  }, [filteredEventLog, t])

  // Clear logs
  const handleClearLogs = () => {
    setEventLog([])
    toast.success(t('diagnostics.logsCleared'))
  }

  // Real backend connectivity: poll /api/health so the connection banner and
  // status card reflect the live backend instead of a fake toggle.
  useEffect(() => {
    let active = true
    const check = async () => {
      // Skip polling when the tab is hidden — the TopBar already polls
      // /api/health every 15s, so we only need our own poll when the user
      // is actually looking at this page.
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
      try {
        await api.system.health()
        if (active) setIsConnected(true)
      } catch {
        if (active) setIsConnected(false)
      }
    }
    check()
    const id = setInterval(check, 15000)
    // Resume immediately when the tab becomes visible again.
    const onVisible = () => {
      if (document.visibilityState === 'visible') check()
    }
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', onVisible)
    }
    return () => {
      active = false
      clearInterval(id)
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', onVisible)
      }
    }
  }, [])

  return (
    <AppShell title={t('nav.diagnostics')} subtitle={t('diagnostics.subtitle')}>
      <div className="space-y-6 animate-fade-in">
        {/* Connection warning banner */}
        {!isConnected && (
          <div className="flex items-center justify-between rounded-2xl border border-status-unavailable/30 bg-status-unavailable/5 px-5 py-4 animate-slide-up">
            <div className="flex items-center gap-3">
              <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-status-unavailable/10">
                <WifiOff className="h-5 w-5 text-status-unavailable" />
              </div>
              <div>
                <p className="text-sm font-medium text-foreground">{t('diagnostics.connLostBanner')}</p>
                <p className="text-xs text-muted-foreground">
                  {t('diagnostics.connLostBannerDesc')}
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
              {isReconnecting ? t('diagnostics.reconnecting') : t('diagnostics.reconnect')}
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
                <span className="text-sm">{t('dashboard.kpi.upload')}</span>
              </div>
              <span className="h-2 w-2 rounded-full bg-primary animate-pulse" />
            </div>
            <p className="mt-3 text-3xl font-bold tabular-nums text-foreground">
              {formatSpeedI18n(traffic.upload, locale)}
            </p>
          </div>

          {/* Download */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-2 text-muted-foreground">
                <ArrowDownRight className="h-4 w-4" />
                <span className="text-sm">{t('dashboard.kpi.download')}</span>
              </div>
              <span className="h-2 w-2 rounded-full bg-status-healthy animate-pulse" />
            </div>
            <p className="mt-3 text-3xl font-bold tabular-nums text-foreground">
              {formatSpeedI18n(traffic.download, locale)}
            </p>
          </div>

          {/* Success Rate */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="flex items-center gap-2 text-muted-foreground">
              <Activity className="h-4 w-4" />
              <span className="text-sm">{t('diagnostics.successRate')}</span>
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

          {/* Forward Success Rate — real proxy forwarding from the entry listener */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="flex items-center gap-2 text-muted-foreground">
              <TrendingUp className="h-4 w-4" />
              <span className="text-sm">{t('nodeDrawer.forwardRate')}</span>
            </div>
            <p
              className={cn(
                'mt-3 text-3xl font-bold tabular-nums',
                forwardRate === null
                  ? 'text-muted-foreground'
                  : forwardRate >= 90
                    ? 'text-status-healthy'
                    : forwardRate >= 70
                      ? 'text-status-pending'
                      : 'text-status-unavailable',
              )}
            >
              {forwardRate === null ? '-' : `${forwardRate}%`}
            </p>
          </div>

          {/* Connection Status — click to retry when disconnected */}
          <div
            className={cn(
              'rounded-2xl border border-border bg-card p-5 transition-colors',
              !isConnected && 'cursor-pointer hover:bg-muted/30',
            )}
            onClick={() => {
              if (!isConnected) handleReconnect()
            }}
          >
            <div className="flex items-center gap-2 text-muted-foreground">
              {isConnected ? (
                <Wifi className="h-4 w-4" />
              ) : (
                <WifiOff className="h-4 w-4" />
              )}
              <span className="text-sm">{t('diagnostics.connection')}</span>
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
                {isReconnecting ? t('diagnostics.reconnecting') : isConnected ? t('diagnostics.connected') : t('diagnostics.disconnected')}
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
            {t('diagnostics.runHealthCheck')}
          </Button>
          <Button variant="outline" onClick={handleExportLogs} className="gap-2">
            <Download className="h-4 w-4" />
            {t('diagnostics.exportLogs')}
          </Button>
        </div>

        {/* Charts row */}
        <div className="grid grid-cols-2 gap-6">
          {/* Traffic trend */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="mb-4">
              <h3 className="text-sm font-medium text-foreground">{t('trafficChart.title')}</h3>
              <p className="text-xs text-muted-foreground">{t('trafficChart.subtitle')}</p>
            </div>
            <div className="h-[200px]">
              <ResponsiveContainer width="100%" height="100%">
                <AreaChart
                  data={trafficData.map((d) => ({
                    ...d,
                    time: new Date(d.timestamp).toLocaleTimeString(locale, {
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
                    tickFormatter={(v) => formatBytesI18n(v, locale).split(' ')[0]}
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
                              {e.name}: {formatBytesI18n(e.value as number, locale)}
                            </p>
                          ))}
                        </div>
                      )
                    }}
                  />
                  <Area
                    type="monotone"
                    dataKey="upload"
                    name={t('trafficChart.upload')}
                    stroke="oklch(0.7 0.15 260)"
                    strokeWidth={2}
                    fill="url(#diagUpload)"
                  />
                  <Area
                    type="monotone"
                    dataKey="download"
                    name={t('trafficChart.download')}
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
              <h3 className="text-sm font-medium text-foreground">{t('diagnostics.errorDistTitle')}</h3>
              <p className="text-xs text-muted-foreground">{t('diagnostics.errorDistDesc')}</p>
            </div>
            <div className="h-[200px]">
              <ResponsiveContainer width="100%" height="100%">
                <BarChart data={errorDist} layout="vertical">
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
                    {errorDist.map((_, i) => (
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
              <h3 className="text-sm font-medium text-foreground">{t('diagnostics.problematicTitle')}</h3>
              <p className="text-xs text-muted-foreground">{t('diagnostics.problematicDesc')}</p>
            </div>
            <div className="space-y-2">
              {problematicNodes.map((node, i) => (
                <div
                  key={node.id}
                  className="flex items-center justify-between rounded-lg bg-muted/30 p-3 cursor-pointer transition-colors hover:bg-muted/50"
                  onClick={() => {
                    toast.info(node.name, {
                      description: t('diagnostics.problematicToast', { failures: node.failureCount, successes: node.successCount }),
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
                        {t('diagnostics.failuresCount', { count: node.failureCount })}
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
              <h3 className="text-sm font-medium text-foreground">{t('diagnostics.topTrafficTitle')}</h3>
              <p className="text-xs text-muted-foreground">{t('diagnostics.topTrafficDesc')}</p>
            </div>
            <div className="space-y-2">
              {topTrafficNodes.map((node, i) => (
                <div
                  key={node.id}
                  className="flex items-center justify-between rounded-lg bg-muted/30 p-3 cursor-pointer transition-colors hover:bg-muted/50"
                  onClick={() => {
                    toast.info(node.name, {
                      description: t('diagnostics.topTrafficToast', { upload: formatBytesI18n(node.uploadTotal ?? 0, locale), download: formatBytesI18n(node.downloadTotal ?? 0, locale) }),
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
                    {formatBytesI18n(node.downloadTotal ?? 0, locale)}
                  </span>
                </div>
              ))}
            </div>
          </div>

          {/* Event log */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="mb-4 flex items-center justify-between">
              <div>
                <h3 className="text-sm font-medium text-foreground">{t('diagnostics.eventLogTitle')}</h3>
                <p className="text-xs text-muted-foreground">
                  {t('diagnostics.entriesCount', { count: filteredEventLog.length })}{isLogPaused ? ` ${t('diagnostics.paused')}` : ''}
                </p>
              </div>
              <div className="flex items-center gap-1">
                <Button
                  variant="ghost"
                  size="icon"
                  className="h-7 w-7"
                  onClick={() => {
                    setIsLogPaused((p) => {
                      isLogPausedRef.current = !p
                      return !p
                    })
                  }}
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
                  placeholder={t('common.search')}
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
                  <SelectItem value="all">{t('common.all')}</SelectItem>
                  <SelectItem value="info">{t('diagnostics.levelInfo')}</SelectItem>
                  <SelectItem value="warn">{t('diagnostics.levelWarn')}</SelectItem>
                  <SelectItem value="error">{t('diagnostics.levelError')}</SelectItem>
                </SelectContent>
              </Select>
            </div>

            <ScrollArea className="h-[240px]">
              <div className="space-y-1.5 font-mono text-xs">
                {filteredEventLog.length === 0 ? (
                  <p className="text-center text-muted-foreground py-4">{t('diagnostics.noLogEntries')}</p>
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
            <h3 className="text-sm font-medium text-foreground">{t('diagnostics.healthTimeline')}</h3>
            <p className="text-xs text-muted-foreground">{t('diagnostics.healthTimelineDesc')}</p>
          </div>
          <div className="flex gap-4 overflow-x-auto pb-2">
            {events.map((event) => (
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
                      {formatRelativeTimeI18n(event.timestamp, locale)}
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
      <Dialog
        open={showHealthCheckDialog}
        onOpenChange={(open) => {
          setShowHealthCheckDialog(open)
          if (!open && checkCleanup.current) {
            checkCleanup.current()
            checkCleanup.current = null
          }
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('diagnostics.healthCheckTitle')}</DialogTitle>
            <DialogDescription>
              {t('diagnostics.healthCheckDesc')}
            </DialogDescription>
          </DialogHeader>

          <div className="py-4">
            <Progress value={healthCheckProgress} className="h-2" />
            <p className="mt-2 text-sm text-muted-foreground text-center">
              {t('diagnostics.nodesChecked', { checked: healthCheckResults?.checked || 0, total: healthCheckResults?.total || 0 })}
            </p>

            {healthCheckResults && !isRunningHealthCheck && (
              <div className="mt-4 grid grid-cols-2 gap-4">
                <div className="rounded-lg bg-status-healthy/10 p-4 text-center">
                  <CheckCircle className="h-6 w-6 text-status-healthy mx-auto" />
                  <p className="mt-2 text-2xl font-bold text-status-healthy">
                    {healthCheckResults.healthy}
                  </p>
                  <p className="text-xs text-muted-foreground">{t('status.healthy')}</p>
                </div>
                <div className="rounded-lg bg-status-unavailable/10 p-4 text-center">
                  <AlertTriangle className="h-6 w-6 text-status-unavailable mx-auto" />
                  <p className="mt-2 text-2xl font-bold text-status-unavailable">
                    {healthCheckResults.unhealthy}
                  </p>
                  <p className="text-xs text-muted-foreground">{t('diagnostics.unhealthy')}</p>
                </div>
              </div>
            )}
          </div>

          <DialogFooter>
            <Button
              onClick={() => setShowHealthCheckDialog(false)}
              disabled={isRunningHealthCheck}
            >
              {isRunningHealthCheck ? t('diagnostics.running') : t('common.close')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </AppShell>
  )
}
