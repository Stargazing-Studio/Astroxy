'use client'

import { Hint } from '@/components/ui/hint'
import type { RefreshRequest } from '@/lib/page-refresh'
import { useTrafficSpeed } from '@/hooks/use-traffic-speed'

import { useState, useEffect, useMemo, useCallback, useRef } from 'react'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { LiveConnections } from '@/components/live-connections'
import { LiveTail } from '@/components/live-tail'
import { CheckCoverage } from '@/components/check-coverage'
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
  DashboardStats,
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
import { useHealthStatus } from '@/hooks/use-health'
import { useGlobalCheckJob } from '@/lib/check-job-context'
import { useAuth } from '@/lib/auth-context'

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
  const { t } = useI18n()
  return <AppShell title={t('nav.diagnostics')} subtitle={t('diagnostics.subtitle')}>
    <Tabs defaultValue="overview">
      <TabsList className="mb-6 flex h-auto w-fit max-w-full flex-wrap" aria-label={t('nav.diagnostics')}>
        <TabsTrigger value="overview">{t('workspace.diagnosticOverview')}</TabsTrigger>
        <TabsTrigger value="connections">{t('connections.title')}</TabsTrigger>
        <TabsTrigger value="logs">{t('liveTail.title')}</TabsTrigger>
      </TabsList>
      <TabsContent value="overview"><DiagnosticsOverview /></TabsContent>
      <TabsContent value="connections"><LiveConnections /></TabsContent>
      <TabsContent value="logs"><LiveTail /></TabsContent>
    </Tabs>
  </AppShell>
}

function DiagnosticsOverview() {
  const { role } = useAuth()
  const canEdit = role === 'admin' || role === 'operator'
  const { t, locale } = useI18n()
  const traffic = useTrafficSpeed()
  // Connectivity comes from the shared app-wide health store (the top bar and
  // sidebar subscribe to the same poll), so this page adds no extra request.
  // 'connecting' is treated as still-connected to avoid a banner flash before
  // the first response lands.
  const health = useHealthStatus()
  const isConnected = health !== 'offline'
  const [isReconnecting, setIsReconnecting] = useState(false)

  const [showHealthCheckDialog, setShowHealthCheckDialog] = useState(false)
  const checkJob = useGlobalCheckJob()!
  const isRunningHealthCheck = checkJob.running
  const healthCheckResults = checkJob.progress ? { ...checkJob.progress, checked: checkJob.progress.done } : null
  const healthCheckProgress = healthCheckResults?.total
    ? Math.min(100, healthCheckResults.done / healthCheckResults.total * 100)
    : healthCheckResults && !checkJob.running && !checkJob.error ? 100 : 0

  // Data from the backend.
  const [stats, setStats] = useState<DashboardStats | null>(null)
  const [problemNodes, setProblemNodes] = useState<ProxyNode[] | null>(null)
  const [topTrafficNodes, setTopTrafficNodes] = useState<ProxyNode[]>([])
  const [events, setEvents] = useState<HealthEvent[]>([])
  const [trafficData, setTrafficData] = useState<TrafficData[]>([])
  const [errorDist, setErrorDist] = useState<ErrorDistribution[]>([])
  const [latencyDist, setLatencyDist] = useState<LatencyDistribution[]>([])
  const [loadError, setLoadError] = useState<string | null>(null)
  const loadGeneration = useRef(0)

  // Event log state
  const [eventLog, setEventLog] = useState<LogEvent[]>([])
  const [logFilter, setLogFilter] = useState<'all' | 'info' | 'warn' | 'error'>('all')
  const [logSearch, setLogSearch] = useState('')
  const [isLogPaused, setIsLogPaused] = useState(false)
  const nextLogId = useRef(1)
  const isLogPausedRef = useRef(false)

  // Load diagnostics data once on mount.
  const loadAll = useCallback(async () => {
    const generation = ++loadGeneration.current
    const results = await Promise.allSettled([
      api.stats.get(),
      api.diagnostics.problematic(5),
      api.diagnostics.topTraffic(5),
      api.events.list(20),
      api.traffic.list(24),
      api.diagnostics.errorDistribution(),
      api.diagnostics.latencyDistribution(),
      api.logs.list({ limit: 100 }),
    ])
    if (generation !== loadGeneration.current) return false
    const failures = results.filter((result) => result.status === 'rejected')
    setLoadError(failures.map((result) => result.reason instanceof Error ? result.reason.message : String(result.reason)).join('; ') || null)
    const [summary, problems, topTraffic, ev, tr, ed, ld, lg] = results
    if (summary.status === 'fulfilled') setStats(summary.value)
    if (problems.status === 'fulfilled') setProblemNodes(problems.value)
    if (topTraffic.status === 'fulfilled') setTopTrafficNodes(topTraffic.value)
    if (ev.status === 'fulfilled') setEvents(ev.value)
    if (tr.status === 'fulfilled') setTrafficData(tr.value)
    if (ed.status === 'fulfilled') setErrorDist(ed.value)
    if (ld.status === 'fulfilled') setLatencyDist(ld.value)
    if (lg.status === 'fulfilled') {
    const logItems: LogEntry[] =
      lg.status === 'fulfilled' && 'items' in lg.value ? lg.value.items : []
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
    }
    return failures.length === 0
  }, [])

  useEffect(() => {
    void loadAll()
    return () => { loadGeneration.current += 1 }
  }, [loadAll])

  useEffect(() => {
    const refresh = (event: Event) => {
      const result = loadAll()
      ;(event as CustomEvent<RefreshRequest>).detail?.waitUntil(result)
    }
    window.addEventListener('app:refresh', refresh)
    return () => window.removeEventListener('app:refresh', refresh)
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

  const totalRequests = (stats?.probeSuccessCount ?? 0) + (stats?.probeFailureCount ?? 0)
  const successRate = totalRequests > 0 ? Math.round((stats!.probeSuccessCount! / totalRequests) * 100) : null
  const totalForward = (stats?.forwardSuccessCount ?? 0) + (stats?.forwardFailureCount ?? 0)
  const forwardRate = totalForward > 0 ? Math.round((stats!.forwardSuccessCount! / totalForward) * 100) : null
  const problematicNodes = (problemNodes ?? []).map((node) => ({
    ...node,
    failureRate: node.successCount + node.failureCount > 0 ? node.failureCount / (node.successCount + node.failureCount) : 0,
  }))

  // Filtered event log
  const filteredEventLog = useMemo(() => {
    return eventLog.filter(event => {
      if (logFilter !== 'all' && event.level !== logFilter) return false
      if (logSearch && !event.message.toLowerCase().includes(logSearch.toLowerCase())) return false
      return true
    })
  }, [eventLog, logFilter, logSearch])

  // Handle reconnection (probes the backend health endpoint directly; the
  // shared poll picks up the resulting state on its next tick).
  const handleReconnect = async () => {
    setIsReconnecting(true)
    try {
      await api.system.health()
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

  const handleHealthCheck = () => {
    setShowHealthCheckDialog(true)
    if (!checkJob.running) void checkJob.start()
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

  // Real backend connectivity comes from the shared useHealthStatus store (see
  // the top of this component) — the connection banner and status card reflect
  // the live backend without this page polling /api/health on its own.

  return (
    <>
      <div className="space-y-6 animate-fade-in">
        <CheckCoverage />
        {loadError && <div role="alert" className="rounded-xl border border-destructive/30 p-4 text-sm text-destructive">
          {t('common.loadFailed')}: {loadError}
          <Button variant="outline" className="ml-3" onClick={() => loadAll()}>{t('common.retry')}</Button>
        </div>}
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
        <div className="grid grid-cols-2 gap-4 lg:grid-cols-3 xl:grid-cols-5">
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
              {formatSpeedI18n(traffic.upload ?? stats?.currentUploadSpeed ?? 0, locale)}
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
              {formatSpeedI18n(traffic.download ?? stats?.currentDownloadSpeed ?? 0, locale)}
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
                successRate === null ? 'text-muted-foreground' : successRate >= 90
                  ? 'text-status-healthy'
                  : successRate >= 70
                    ? 'text-status-pending'
                    : 'text-status-unavailable'
              )}
            >
              {successRate === null ? '-' : `${successRate}%`}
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
            disabled={!canEdit && !isRunningHealthCheck}
            className="gap-2"
          >
            {isRunningHealthCheck ? (
              <Loader2 className="h-4 w-4 animate-spin" />
            ) : (
              <Zap className="h-4 w-4" />
            )}
            {isRunningHealthCheck ? t('checkProgress.view') : t('diagnostics.runHealthCheck')}
          </Button>
          <Button variant="outline" onClick={handleExportLogs} className="gap-2">
            <Download className="h-4 w-4" />
            {t('diagnostics.exportLogs')}
          </Button>
        </div>

        {/* Charts row */}
        <div className="grid grid-cols-1 gap-6 xl:grid-cols-2">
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
        <div className="grid grid-cols-1 gap-6 xl:grid-cols-3">
          {/* Problematic nodes */}
          <div className="rounded-2xl border border-border bg-card p-5">
            <div className="mb-4">
              <h3 className="text-sm font-medium text-foreground">{t('diagnostics.problematicTitle')}</h3>
              <p className="text-xs text-muted-foreground">{t('diagnostics.problematicDesc')}</p>
            </div>
            <div className="space-y-2">
              {problemNodes !== null && problematicNodes.length === 0 && (
                <p className="py-3 text-sm text-muted-foreground">{t('diagnostics.noProbeFailures')}</p>
              )}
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
                  aria-label={t(isLogPaused ? 'workspace.resumeLog' : 'workspace.pauseLog')}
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
                  aria-label={t('workspace.clearLog')}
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
                      <Hint content={event.timestamp.toLocaleString(locale)}><time tabIndex={0} className="text-muted-foreground shrink-0" dateTime={event.timestamp.toISOString()} >{event.timestamp.toLocaleTimeString(locale, { hour12: false })}</time></Hint>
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

            {checkJob.error && <p role="alert" className="mt-4 text-sm text-destructive">{checkJob.error}</p>}
            {healthCheckResults && !isRunningHealthCheck && !checkJob.error && (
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
            >
              {t('common.close')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}
