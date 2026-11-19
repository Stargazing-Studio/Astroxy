'use client'

import { useMemo, useState } from 'react'
import { AppShell } from '@/components/app-shell'
import { ResourceState } from '@/components/resource-state'
import { KPICard } from '@/components/dashboard/kpi-card'
import { TrafficChart } from '@/components/dashboard/traffic-chart'
import { HealthDonut } from '@/components/dashboard/health-donut'
import { RegionalChart } from '@/components/dashboard/regional-chart'
import { RecentEvents } from '@/components/dashboard/recent-events'
import { QuickActions } from '@/components/dashboard/quick-actions'
import { SourceSummary } from '@/components/dashboard/source-summary'
import { WorkflowLinks } from '@/components/dashboard/workflow-links'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'
import { refreshPage } from '@/lib/page-refresh'
import { toast } from 'sonner'
import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useTrafficSpeed } from '@/hooks/use-traffic-speed'
import {
  DashboardStats,
  DistributeStats,
  HealthEvent,
  RegionGroup,
  Source,
  TrafficData,
} from '@/lib/types'
import { formatBytesI18n, formatSpeedI18n } from '@/lib/format-i18n'
import { useI18n } from '@/lib/i18n'
import {
  Network,
  CheckCircle,
  Ban,
  Clock,
  ArrowUpRight,
  ArrowDownRight,
  AlertTriangle,
  X,
  RefreshCw,
  Send,
  Globe,
  Share2,
  Layers,
} from 'lucide-react'

// System health banner component
function SystemHealthBanner({ events }: { events: HealthEvent[] | null }) {
  const { t } = useI18n()
  const [isVisible, setIsVisible] = useState(true)

  const criticalEvents = useMemo(
    () =>
      (events || []).filter(
        (e) => e.type === 'unhealthy' || e.type === 'blacklisted',
      ).slice(0, 2),
    [events],
  )

  const hasIssues = criticalEvents.length > 0

  if (!isVisible || !hasIssues) return null

  return (
    <div className="mb-6 animate-slide-up">
      <div className="flex items-center justify-between rounded-2xl border border-status-pending/30 bg-status-pending/5 px-4 py-3">
        <div className="flex items-center gap-3">
          <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-status-pending/10">
            <AlertTriangle className="h-4 w-4 text-status-pending" />
          </div>
          <div>
            <p className="text-sm font-medium text-foreground">
              {t(criticalEvents.length > 1 ? 'dashboard.bannerAttentionPlural' : 'dashboard.bannerAttention', { n: criticalEvents.length })}
            </p>
            <p className="text-xs text-muted-foreground">
              {criticalEvents.map((e) => e.nodeName).join(', ')}
            </p>
          </div>
        </div>
        <div className="flex items-center gap-2">
          <Button variant="ghost" size="sm" className="h-8 text-xs" asChild>
            <a href="/nodes?status=unavailable">{t('dashboard.viewIssues')}</a>
          </Button>
          <Button
            variant="ghost"
            size="icon"
            className="h-8 w-8"
            onClick={() => setIsVisible(false)}
            aria-label={t('common.close')}
          >
            <X className="h-4 w-4" />
          </Button>
        </div>
      </div>
    </div>
  )
}

// Last updated indicator
function LastUpdated({ updatedAt }: { updatedAt: Date | null }) {
  const { t, locale } = useI18n()
  const [isRefreshing, setIsRefreshing] = useState(false)
  const handleRefresh = async () => {
    if (isRefreshing) return
    setIsRefreshing(true)
    try {
      const result = await refreshPage()
      if (result.failed > 0) toast.error(t('topbar.refreshPartial'), { description: t('topbar.refreshPartialDesc', { succeeded: result.succeeded, total: result.total }) })
    } finally { setIsRefreshing(false) }
  }
  const lastUpdate = updatedAt
  const timeStr = lastUpdate
    ? lastUpdate.toLocaleTimeString(locale, { hour: '2-digit', minute: '2-digit' })
    : '--:--'

  return (
    <div className="flex items-center gap-2 text-xs text-muted-foreground">
      <span>{t('dashboard.lastUpdated', { time: timeStr })}</span>
      <button
        aria-label={t('common.refresh')}
        onClick={handleRefresh}
        disabled={isRefreshing}
        className="p-1 rounded hover:bg-muted transition-colors disabled:opacity-50"
      >
        <RefreshCw className={cn('h-3 w-3', isRefreshing && 'animate-spin')} />
      </button>
    </div>
  )
}

export default function DashboardPage() {
  const { t, locale } = useI18n()
  const statsFetch = useFetch<DashboardStats>(() => api.stats.get(), [], { pollMs: 10000 })
  const eventsFetch = useFetch<HealthEvent[]>(() => api.events.list(50), [], { pollMs: 10000 })
  const trafficFetch = useFetch<TrafficData[]>(() => api.traffic.list(24), [], { pollMs: 15000 })
  const sourcesFetch = useFetch<Source[]>(() => api.sources.list(), [], { pollMs: 30000 })
  const regionsFetch = useFetch<RegionGroup[]>(() => api.groups.byRegion(), [], { pollMs: 30000 })
  const healthFetch = useFetch(() => api.system.health(), [], { pollMs: 30000 })
  const isDistributor = healthFetch.data?.mode === 'distributor'
  const distributeStatsFetch = useFetch<DistributeStats>(() => api.distribute.stats(), [], { pollMs: 30000, skipInitial: !isDistributor })

  // Live traffic via WebSocket.
  const liveTraffic = useTrafficSpeed()

  const stats = statsFetch.data
  const uploadSpeed = liveTraffic.upload ?? stats?.currentUploadSpeed
  const downloadSpeed = liveTraffic.download ?? stats?.currentDownloadSpeed

  return (
    <AppShell title={t('dashboard.title')} subtitle={t('dashboard.subtitle')}>
      <div className="space-y-6">
        {/* System health banner */}
        <SystemHealthBanner events={eventsFetch.data} />

        {/* Header with mode badge + last updated */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            {healthFetch.data?.mode && (
              <span
                className={cn(
                  "inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium",
                  isDistributor
                    ? "border-primary/30 bg-primary/10 text-primary"
                    : "border-status-healthy/30 bg-status-healthy/10 text-status-healthy"
                )}
              >
                {isDistributor ? (
                  <Send className="h-3 w-3" />
                ) : (
                  <Globe className="h-3 w-3" />
                )}
                {isDistributor
                  ? t('dashboard.modeBadgeDistributor')
                  : t('dashboard.modeBadgeProxy')}
              </span>
            )}
          </div>
          <LastUpdated updatedAt={statsFetch.updatedAt} />
        </div>

        <ResourceState label={t('dashboard.kpi.totalNodes')} state={statsFetch} />
        <ResourceState label={t('nav.settings')} state={healthFetch} />
        {isDistributor && <ResourceState label={t('nav.distribute')} state={distributeStatsFetch} />}

        {/* KPI Cards - responsive grid */}
        <div className="grid grid-cols-2 gap-px overflow-hidden rounded-xl border border-border bg-card p-1 sm:grid-cols-3 xl:grid-cols-6">
          <div >
            <KPICard
              title={t('dashboard.kpi.totalNodes')}
              value={stats?.totalNodes ?? (statsFetch.loading ? '…' : '—')}
              icon={Network}
              variant="info"
              href="/nodes"
            />
          </div>
          <div >
            <KPICard
              title={t('dashboard.kpi.healthy')}
              value={stats?.healthyNodes ?? (statsFetch.loading ? '…' : '—')}
              icon={CheckCircle}
              variant="healthy"
              href="/nodes?status=healthy"
            />
          </div>
          <div >
            <KPICard
              title={t('dashboard.kpi.blacklisted')}
              value={stats?.blacklistedNodes ?? (statsFetch.loading ? '…' : '—')}
              icon={Ban}
              variant="danger"
              href="/nodes?status=blacklisted"
            />
          </div>
          <div >
            <KPICard
              title={t('dashboard.kpi.pending')}
              value={stats?.pendingNodes ?? (statsFetch.loading ? '…' : '—')}
              icon={Clock}
              variant="warning"
              href="/nodes?status=pending"
            />
          </div>
          <div >
            {isDistributor ? (
              <KPICard
                title={t('dashboard.kpi.available')}
                value={distributeStatsFetch.data?.totalAvailable ?? (distributeStatsFetch.loading ? '…' : '—')}
                icon={Share2}
                variant="info"
                href="/distribute"
              />
            ) : (
              <KPICard
                title={t('dashboard.kpi.upload')}
                value={uploadSpeed == null ? '—' : formatSpeedI18n(uploadSpeed, locale)}
                subtitle={stats ? formatBytesI18n(stats.totalUpload, locale) : undefined}
                icon={ArrowUpRight}
                variant="default"
                href="/diagnostics"
              />
            )}
          </div>
          <div >
            {isDistributor ? (
              <KPICard
                title={t('dashboard.kpi.sources')}
                value={sourcesFetch.data?.length ?? (sourcesFetch.loading ? '…' : '—')}
                icon={Layers}
                variant="default"
                href="/sources"
              />
            ) : (
              <KPICard
                title={t('dashboard.kpi.download')}
                value={downloadSpeed == null ? '—' : formatSpeedI18n(downloadSpeed, locale)}
                subtitle={stats ? formatBytesI18n(stats.totalDownload, locale) : undefined}
                icon={ArrowDownRight}
                variant="default"
                href="/diagnostics"
              />
            )}
          </div>
        </div>

        <WorkflowLinks />

        {/* Main content - 2 rows layout */}
        <div className="space-y-6">
          {/* Row 1: Traffic Chart (proxy mode) / distributor notice (distributor mode) + Quick Actions */}
          <div className="grid grid-cols-1 gap-6 lg:grid-cols-5">
            {isDistributor ? (
              <div className="lg:col-span-3">
                <div className="flex h-full flex-col items-center justify-center rounded-2xl border border-border bg-card p-8 text-center">
                  <div className="flex h-12 w-12 items-center justify-center rounded-xl bg-primary/10">
                    <Share2 className="h-6 w-6 text-primary" />
                  </div>
                  <p className="mt-4 text-sm font-medium text-foreground">
                    {t('dashboard.distributorNoticeTitle')}
                  </p>
                  <p className="mt-1 max-w-md text-xs text-muted-foreground">
                    {t('dashboard.distributorNoticeDesc')}
                  </p>
                </div>
              </div>
            ) : (
              <div className="lg:col-span-3">
                <ResourceState label={t('trafficChart.title')} state={trafficFetch}><TrafficChart
                  data={trafficFetch.data}
                  loading={trafficFetch.loading}
                  liveUpload={liveTraffic.upload}
                  liveDownload={liveTraffic.download}
                /></ResourceState>
              </div>
            )}
            <div className="lg:col-span-2">
              <QuickActions />
            </div>
          </div>

          {/* Row 2: Health + Regional + Source Summary */}
          <div className="grid grid-cols-1 gap-6 md:grid-cols-2 xl:grid-cols-3">
            <div >
              {stats && <HealthDonut stats={stats} loading={statsFetch.loading} />}
            </div>
            <div >
              <ResourceState label={t('regionalChart.title')} state={regionsFetch}><RegionalChart data={regionsFetch.data} loading={regionsFetch.loading} /></ResourceState>
            </div>
            <div className="md:col-span-2 xl:col-span-1">
              <ResourceState label={t('nav.sources')} state={sourcesFetch}><SourceSummary sources={sourcesFetch.data} loading={sourcesFetch.loading} /></ResourceState>
            </div>
          </div>

          {/* Row 3: Recent Events - full width */}
          <div >
            <ResourceState label={t('recentEvents.title')} state={eventsFetch}><RecentEvents events={eventsFetch.data} loading={eventsFetch.loading} /></ResourceState>
          </div>
        </div>
      </div>
    </AppShell>
  )
}
