'use client'

import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Sheet, SheetContent, SheetHeader, SheetTitle } from '@/components/ui/sheet'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { StatusBadge } from '@/components/status-badge'
import { QualityBadge } from '@/components/quality-badge'
import { ProxyNode, HealthEvent } from '@/lib/types'
import { formatBytesI18n } from '@/lib/format-i18n'
import { formatRelativeTimeI18n } from '@/lib/format-i18n'
import { api, ApiError } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { cn } from '@/lib/utils'
import { toast } from 'sonner'
import { useI18n } from '@/lib/i18n'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import {
  Globe,
  Wifi,
  Clock,
  Activity,
  TrendingUp,
  TrendingDown,
  AlertCircle,
  Ban,
  RefreshCw,
  Trash2,
  Copy,
  Power,
  PowerOff,
  CheckCircle,
  XCircle,
  Loader2,
  ExternalLink,
  ShieldCheck,
} from 'lucide-react'

interface NodeDrawerProps {
  node: ProxyNode | null
  open: boolean
  onClose: () => void
  // onChanged fires after any mutating action (probe/blacklist/remove/enable/
  // disable) succeeds so the parent list/stats can refresh. Probe does not
  // mutate the node list, but it does update latency/health so a refresh keeps
  // the parent table in sync with the drawer's fresh probe result.
  onChanged?: () => void
}

type ActionType = 'probe' | 'blacklist' | 'remove' | 'enable' | 'disable'

export function NodeDrawer({ node, open, onClose, onChanged }: NodeDrawerProps) {
  const { t, locale } = useI18n()
  const [activeTab, setActiveTab] = useState('overview')
  const [confirmAction, setConfirmAction] = useState<ActionType | null>(null)
  const [loadingAction, setLoadingAction] = useState<ActionType | null>(null)

  // Fetch events relevant to this node whenever it changes.
  const eventsFetch = useFetch<HealthEvent[]>(
    () => (node ? api.events.list(100) : Promise.resolve([])),
    [node?.id],
  )

  if (!node) return null

  const successRate =
    node.successCount + node.failureCount > 0
      ? Math.round((node.successCount / (node.successCount + node.failureCount)) * 100)
      : 0
  const fwdSuccess = node.forwardSuccessCount ?? 0
  const fwdFailure = node.forwardFailureCount ?? 0
  const forwardRate =
    fwdSuccess + fwdFailure > 0
      ? Math.round((fwdSuccess / (fwdSuccess + fwdFailure)) * 100)
      : null
  const hasForwardHistory = fwdSuccess + fwdFailure > 0

  // Filter timeline events for this node (match by name or id).
  const nodeEvents = (eventsFetch.data || [])
    .filter((e) => e.nodeName === node.name || e.nodeId === node.id)
    .slice(0, 10)

  const handleCopyUri = async () => {
    // Prefer the server-built canonical share-link (ss/vmess/trojan/vless/…
    // with credentials + transport intact) so the copied URI round-trips back
    // into a v2ray client. Fall back to a plain scheme://host:port for the
    // HTTP-family schemes when the backend did not build one (should not
    // happen in practice — sub.URI emits one — but be defensive: a missing
    // uri must still copy something usable rather than an empty string).
    let uri = node.uri
    if (!uri) {
      const host = node.host || node.name
      const port = node.port || 443
      uri = `${node.protocol.toLowerCase()}://${host}:${port}`
    }
    try {
      await navigator.clipboard.writeText(uri)
      toast.success(t('nodeDrawer.uriCopied'))
    } catch {
      toast.error(t('nodeDrawer.uriCopyFailed'))
    }
  }

  const handleAction = async (action: ActionType) => {
    if (action === 'remove' || action === 'blacklist') {
      setConfirmAction(action)
      return
    }
    executeAction(action)
  }

  const executeAction = async (action: ActionType) => {
    setLoadingAction(action)
    setConfirmAction(null)

    try {
      if (action === 'probe') {
        const res = await api.nodes.probe(node.id)
        toast.success(t('nodeDrawer.probeCompleted'), {
          description: res.healthy
            ? t('nodeDrawer.probeHealthy', { name: node.name, latency: res.latency })
            : res.error || t('nodeDrawer.probeNoResponse', { name: node.name }),
        })
      } else if (action === 'blacklist') {
        await api.nodes.blacklist(node.id)
        toast.success(t('nodeDrawer.blacklistedTitle'), { description: t('nodeDrawer.blacklistedDesc', { name: node.name }) })
      } else if (action === 'remove') {
        await api.nodes.remove(node.id)
        toast.success(t('nodeDrawer.removedTitle'), { description: t('nodeDrawer.removedDesc', { name: node.name }) })
      } else if (action === 'enable') {
        await api.nodes.enable(node.id)
        toast.success(t('nodeDrawer.enabledTitle'), { description: t('nodeDrawer.enabledDesc', { name: node.name }) })
      } else if (action === 'disable') {
        await api.nodes.disable(node.id)
        toast.success(t('nodeDrawer.disabledTitle'), { description: t('nodeDrawer.disabledDesc', { name: node.name }) })
      }
      // Every action above mutated node state (probe updates latency/health;
      // the others change list membership or status) so refresh the parent
      // list + stats. Fire on success only — a thrown action falls to catch.
      onChanged?.()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('nodeDrawer.actionFailed')
      toast.error(t('nodeDrawer.actionFailed'), { description: msg })
    } finally {
      setLoadingAction(null)
    }

    if (action === 'remove') {
      onClose()
    }
  }

  return (
    <>
      <Sheet open={open} onOpenChange={onClose}>
        <SheetContent className="w-[520px] overflow-y-auto border-l border-border bg-card p-0 sm:max-w-[520px]">
          <SheetHeader className="sticky top-0 z-10 border-b border-border bg-card/95 px-6 py-4 backdrop-blur-sm">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-3">
                <div className="flex h-10 w-10 items-center justify-center rounded-lg bg-muted">
                  <Globe className="h-5 w-5 text-muted-foreground" />
                </div>
                <div>
                  <SheetTitle className="text-lg font-semibold text-foreground">
                    {node.name}
                  </SheetTitle>
                  <p className="text-xs text-muted-foreground">
                    {node.protocol} · {node.country || node.countryCode || '-'}
                  </p>
                </div>
              </div>
              <div className="flex items-center gap-2">
                <StatusBadge status={node.status} />
                <Button variant="ghost" size="icon" className="h-8 w-8" onClick={handleCopyUri}>
                  <Copy className="h-4 w-4" />
                </Button>
              </div>
            </div>
          </SheetHeader>

          {/* Tabs */}
          <Tabs value={activeTab} onValueChange={setActiveTab} className="flex-1">
            <div className="sticky top-[73px] z-10 border-b border-border bg-card/95 px-6 backdrop-blur-sm">
              <TabsList className="h-10 w-full justify-start gap-4 rounded-none bg-transparent p-0">
                <TabsTrigger
                  value="overview"
                  className="h-10 rounded-none border-b-2 border-transparent px-0 pb-3 pt-3 data-[state=active]:border-primary data-[state=active]:bg-transparent"
                >
                  {t('nodeDrawer.tabOverview')}
                </TabsTrigger>
                <TabsTrigger
                  value="metrics"
                  className="h-10 rounded-none border-b-2 border-transparent px-0 pb-3 pt-3 data-[state=active]:border-primary data-[state=active]:bg-transparent"
                >
                  {t('nodeDrawer.tabMetrics')}
                </TabsTrigger>
                <TabsTrigger
                  value="timeline"
                  className="h-10 rounded-none border-b-2 border-transparent px-0 pb-3 pt-3 data-[state=active]:border-primary data-[state=active]:bg-transparent"
                >
                  {t('nodeDrawer.tabTimeline')}
                </TabsTrigger>
                <TabsTrigger
                  value="actions"
                  className="h-10 rounded-none border-b-2 border-transparent px-0 pb-3 pt-3 data-[state=active]:border-primary data-[state=active]:bg-transparent"
                >
                  {t('nodeDrawer.tabActions')}
                </TabsTrigger>
              </TabsList>
            </div>

            {/* Overview Tab */}
            <TabsContent value="overview" className="mt-0 p-6">
              <div className="space-y-6">
                {/* Stats grid */}
                <div className="grid grid-cols-3 gap-4">
                  <div className="rounded-lg bg-muted/50 p-4">
                    <div className="flex items-center gap-2 text-muted-foreground">
                      <Clock className="h-4 w-4" />
                      <span className="text-xs">{t('common.latency')}</span>
                    </div>
                    <p className={cn(
                      "mt-2 text-xl font-semibold",
                      node.latency === 0 ? 'text-muted-foreground' :
                      node.latency < 100 ? 'text-status-healthy' :
                      node.latency < 200 ? 'text-status-pending' : 'text-status-unavailable'
                    )}>
                      {node.latency > 0 ? `${node.latency}ms` : '-'}
                    </p>
                  </div>
                  <div className="rounded-lg bg-muted/50 p-4">
                    <div className="flex items-center gap-2 text-muted-foreground">
                      <Wifi className="h-4 w-4" />
                      <span className="text-xs">{t('nodeDrawer.connections')}</span>
                    </div>
                    <p className="mt-2 text-xl font-semibold text-foreground">
                      {node.activeConnections}
                    </p>
                  </div>
                  <div className="rounded-lg bg-muted/50 p-4">
                    <div className="flex items-center gap-2 text-muted-foreground">
                      <Activity className="h-4 w-4" />
                      <span className="text-xs" title={t('nodeDrawer.probeRateHint')}>
                        {t('nodeDrawer.successRate')}
                      </span>
                    </div>
                    <p
                      className={cn(
                        'mt-2 text-xl font-semibold',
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
                </div>

                {/* Forward success rate — real proxy forwarding from the entry
                    listener, distinct from the probe-survival grid above. */}
                <div className="rounded-lg border border-border bg-card p-4">
                  <div className="flex items-center justify-between">
                    <div className="flex items-center gap-2 text-muted-foreground">
                      <TrendingUp className="h-4 w-4" />
                      <span className="text-xs" title={t('nodeDrawer.forwardRateHint')}>
                        {t('nodeDrawer.forwardRate')}
                      </span>
                    </div>
                    <span className="text-xs text-muted-foreground">
                      {hasForwardHistory
                        ? `${fwdSuccess.toLocaleString()} / ${(fwdSuccess + fwdFailure).toLocaleString()}`
                        : t('common.unknown')}
                    </span>
                  </div>
                  <p
                    className={cn(
                      'mt-2 text-xl font-semibold',
                      forwardRate === null
                        ? 'text-muted-foreground'
                        : forwardRate >= 90
                          ? 'text-status-healthy'
                          : forwardRate >= 70
                            ? 'text-status-pending'
                            : 'text-status-unavailable'
                    )}
                  >
                    {forwardRate === null ? '-' : `${forwardRate}%`}
                  </p>
                </div>

                {/* IP quality — offline-scored from the exit IP after liveness.
                    Shows the 0-100 score, the type label, and the AS number +
                    organization when the ASN MMDB was loaded. */}
                <div className="rounded-lg border border-border bg-card p-4">
                  <div className="flex items-center justify-between">
                    <div className="flex items-center gap-2 text-muted-foreground">
                      <ShieldCheck className="h-4 w-4" />
                      <span className="text-xs" title={t('quality.labelHint')}>
                        {t('quality.label')}
                      </span>
                    </div>
                    <QualityBadge score={node.ipQualityScore} type={node.ipQualityType} showScore={false} size="md" />
                  </div>
                  <div className="mt-3 flex items-end gap-2">
                    <p
                      className={cn(
                        'text-2xl font-semibold',
                        (node.ipQualityScore ?? 0) === 0
                          ? 'text-muted-foreground'
                          : (node.ipQualityScore ?? 0) >= 80
                            ? 'text-status-healthy'
                            : (node.ipQualityScore ?? 0) >= 50
                              ? 'text-status-pending'
                              : 'text-status-unavailable',
                      )}
                    >
                      {(node.ipQualityScore ?? 0) > 0 ? `${node.ipQualityScore}/100` : '-'}
                    </p>
                  </div>
                  <div className="mt-3 grid grid-cols-2 gap-2 text-xs">
                    <div>
                      <span className="text-muted-foreground">{t('quality.asn')}</span>
                      <p className="font-mono text-foreground">
                        {node.asn && node.asn > 0 ? `AS${node.asn}` : '-'}
                      </p>
                    </div>
                    <div>
                      <span className="text-muted-foreground">{t('quality.asOrg')}</span>
                      <p className="truncate text-foreground" title={node.asOrg || ''}>
                        {node.asOrg || '-'}
                      </p>
                    </div>
                  </div>
                </div>

                {/* Latest error - prominent */}
                {node.latestError && (
                  <div className="rounded-xl border border-status-unavailable/30 bg-status-unavailable/5 p-4">
                    <div className="flex items-start gap-3">
                      <AlertCircle className="h-5 w-5 shrink-0 text-status-unavailable mt-0.5" />
                      <div>
                        <p className="text-sm font-medium text-status-unavailable">{t('nodeDrawer.latestError')}</p>
                        <p className="mt-1 text-sm text-muted-foreground">{node.latestError}</p>
                        <p className="mt-2 text-xs text-muted-foreground">
                          {node.lastFailureAt ? formatRelativeTimeI18n(node.lastFailureAt, locale) : t('common.unknown')}
                        </p>
                      </div>
                    </div>
                  </div>
                )}

                {/* Node info */}
                <div className="space-y-3">
                  <h4 className="text-sm font-medium text-foreground">{t('nodeDrawer.details')}</h4>
                  <div className="space-y-2 text-sm">
                    <div className="flex items-center justify-between py-2 border-b border-border">
                      <span className="text-muted-foreground">{t('common.protocol')}</span>
                      <span className="font-mono text-foreground">{node.protocol}</span>
                    </div>
                    <div className="flex items-center justify-between py-2 border-b border-border">
                      <span className="text-muted-foreground">{t('common.region')}</span>
                      <span className="text-foreground">{node.region || '-'}</span>
                    </div>
                    <div className="flex items-center justify-between py-2 border-b border-border">
                      <span className="text-muted-foreground">{t('common.source')}</span>
                      <span className="text-foreground">{node.source || '-'}</span>
                    </div>
                    <div className="flex items-center justify-between py-2 border-b border-border">
                      <span className="text-muted-foreground">{t('nodeDrawer.created')}</span>
                      <span className="text-foreground">{formatRelativeTimeI18n(node.createdAt, locale)}</span>
                    </div>
                    <div className="flex items-center justify-between py-2">
                      <span className="text-muted-foreground">{t('nodeDrawer.id')}</span>
                      <span className="font-mono text-xs text-muted-foreground">{node.id}</span>
                    </div>
                  </div>
                </div>
              </div>
            </TabsContent>

            {/* Metrics Tab */}
            <TabsContent value="metrics" className="mt-0 p-6">
              <div className="space-y-6">
                {/* Traffic stats */}
                <div className="space-y-3">
                  <h4 className="text-sm font-medium text-foreground">{t('nodeDrawer.traffic')}</h4>
                  <div className="grid grid-cols-2 gap-4">
                    <div className="flex items-center gap-3 rounded-lg border border-border p-4">
                      <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-primary/10">
                        <TrendingUp className="h-4 w-4 text-primary" />
                      </div>
                      <div>
                        <p className="text-xs text-muted-foreground">{t('dashboard.kpi.upload')}</p>
                        <p className="text-lg font-semibold text-foreground">
                          {formatBytesI18n(node.uploadTotal ?? 0, locale)}
                        </p>
                      </div>
                    </div>
                    <div className="flex items-center gap-3 rounded-lg border border-border p-4">
                      <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-status-healthy/10">
                        <TrendingDown className="h-4 w-4 text-status-healthy" />
                      </div>
                      <div>
                        <p className="text-xs text-muted-foreground">{t('dashboard.kpi.download')}</p>
                        <p className="text-lg font-semibold text-foreground">
                          {formatBytesI18n(node.downloadTotal ?? 0, locale)}
                        </p>
                      </div>
                    </div>
                  </div>
                </div>

                {/* Request stats */}
                <div className="space-y-3">
                  <h4 className="text-sm font-medium text-foreground">{t('nodeDrawer.requests')}</h4>
                  <div className="grid grid-cols-2 gap-4">
                    <div className="rounded-lg border border-border p-4">
                      <div className="flex items-center justify-between">
                        <span className="text-xs text-muted-foreground">{t('nodeDrawer.success')}</span>
                        <CheckCircle className="h-4 w-4 text-status-healthy" />
                      </div>
                      <p className="mt-2 text-2xl font-semibold text-status-healthy">
                        {node.successCount.toLocaleString()}
                      </p>
                    </div>
                    <div className="rounded-lg border border-border p-4">
                      <div className="flex items-center justify-between">
                        <span className="text-xs text-muted-foreground">{t('nodeDrawer.failures')}</span>
                        <XCircle className="h-4 w-4 text-status-unavailable" />
                      </div>
                      <p className="mt-2 text-2xl font-semibold text-status-unavailable">
                        {node.failureCount.toLocaleString()}
                      </p>
                    </div>
                  </div>
                </div>

                {/* Timestamps */}
                <div className="space-y-3">
                  <h4 className="text-sm font-medium text-foreground">{t('nodeDrawer.activity')}</h4>
                  <div className="space-y-2">
                    <div className="flex items-center justify-between rounded-lg bg-muted/30 px-4 py-3">
                      <span className="text-sm text-muted-foreground">{t('nodeDrawer.lastSuccess')}</span>
                      <span className="text-sm font-medium text-status-healthy">
                        {node.lastSuccessAt ? formatRelativeTimeI18n(node.lastSuccessAt, locale) : '-'}
                      </span>
                    </div>
                    <div className="flex items-center justify-between rounded-lg bg-muted/30 px-4 py-3">
                      <span className="text-sm text-muted-foreground">{t('nodeDrawer.lastFailure')}</span>
                      <span className="text-sm font-medium text-status-unavailable">
                        {node.lastFailureAt ? formatRelativeTimeI18n(node.lastFailureAt, locale) : '-'}
                      </span>
                    </div>
                  </div>
                </div>
              </div>
            </TabsContent>

            {/* Timeline Tab */}
            <TabsContent value="timeline" className="mt-0 p-6">
              <div className="space-y-4">
                {nodeEvents.length > 0 ? (
                  <div className="relative space-y-4">
                    {/* Timeline line */}
                    <div className="absolute left-[15px] top-2 bottom-2 w-0.5 bg-border" />
                    
                    {nodeEvents.map((event, index) => {
                      const Icon = event.type === 'healthy' || event.type === 'recovered' 
                        ? CheckCircle 
                        : event.type === 'blacklisted' 
                          ? Ban 
                          : XCircle
                      const iconColor = event.type === 'healthy' || event.type === 'recovered'
                        ? 'text-status-healthy bg-status-healthy/10'
                        : event.type === 'blacklisted'
                          ? 'text-status-blacklisted bg-status-blacklisted/10'
                          : 'text-status-unavailable bg-status-unavailable/10'
                      
                      return (
                        <div key={event.id} className="relative flex gap-4 pl-10">
                          <div className={cn('absolute left-0 flex h-8 w-8 items-center justify-center rounded-full', iconColor)}>
                            <Icon className="h-4 w-4" />
                          </div>
                          <div className="flex-1 rounded-lg bg-muted/30 p-3">
                            <div className="flex items-center justify-between">
                              <span className="text-sm font-medium text-foreground capitalize">
                                {event.type}
                              </span>
                              <span className="text-xs text-muted-foreground">
                                {formatRelativeTimeI18n(event.timestamp, locale)}
                              </span>
                            </div>
                            <p className="mt-1 text-xs text-muted-foreground">
                              {event.message}
                            </p>
                          </div>
                        </div>
                      )
                    })}
                  </div>
                ) : (
                  <div className="flex flex-col items-center justify-center py-12 text-center">
                    <div className="flex h-12 w-12 items-center justify-center rounded-full bg-muted">
                      <Clock className="h-6 w-6 text-muted-foreground" />
                    </div>
                    <p className="mt-4 text-sm font-medium text-foreground">{t('nodeDrawer.noEventsTitle')}</p>
                    <p className="mt-1 text-xs text-muted-foreground">
                      {t('nodeDrawer.noEventsDesc')}
                    </p>
                  </div>
                )}
              </div>
            </TabsContent>

            {/* Actions Tab */}
            <TabsContent value="actions" className="mt-0 p-6">
              <div className="space-y-4">
                <Button 
                  className="w-full justify-start gap-3 h-12" 
                  variant="secondary"
                  onClick={() => handleAction('probe')}
                  disabled={loadingAction !== null}
                >
                  {loadingAction === 'probe' ? (
                    <Loader2 className="h-5 w-5 animate-spin" />
                  ) : (
                    <RefreshCw className="h-5 w-5" />
                  )}
                  <div className="text-left">
                    <p className="font-medium">{t('nodeDrawer.probeNode')}</p>
                    <p className="text-xs text-muted-foreground">{t('nodeDrawer.probeNodeDesc')}</p>
                  </div>
                </Button>

                <Button
                  className="w-full justify-start gap-3 h-12"
                  variant="secondary"
                  onClick={handleCopyUri}
                >
                  <Copy className="h-5 w-5" />
                  <div className="text-left">
                    <p className="font-medium">{t('nodeDrawer.copyUri')}</p>
                    <p className="text-xs text-muted-foreground">{t('nodeDrawer.copyUriDesc')}</p>
                  </div>
                </Button>

                {node.status === 'blacklisted' ? (
                  <Button
                    className="w-full justify-start gap-3 h-12"
                    variant="secondary"
                    onClick={() => handleAction('enable')}
                    disabled={loadingAction !== null}
                  >
                    {loadingAction === 'enable' ? (
                      <Loader2 className="h-5 w-5 animate-spin" />
                    ) : (
                      <Power className="h-5 w-5" />
                    )}
                    <div className="text-left">
                      <p className="font-medium">{t('nodeDrawer.enableNode')}</p>
                      <p className="text-xs text-muted-foreground">{t('nodeDrawer.enableNodeDesc')}</p>
                    </div>
                  </Button>
                ) : (
                  <Button
                    className="w-full justify-start gap-3 h-12"
                    variant="secondary"
                    onClick={() => handleAction('blacklist')}
                    disabled={loadingAction !== null}
                  >
                    {loadingAction === 'blacklist' ? (
                      <Loader2 className="h-5 w-5 animate-spin" />
                    ) : (
                      <Ban className="h-5 w-5" />
                    )}
                    <div className="text-left">
                      <p className="font-medium">{t('nodeDrawer.blacklistNode')}</p>
                      <p className="text-xs text-muted-foreground">{t('nodeDrawer.blacklistNodeDesc')}</p>
                    </div>
                  </Button>
                )}

                <Button
                  className="w-full justify-start gap-3 h-12"
                  variant="secondary"
                  onClick={() => handleAction('disable')}
                  disabled={loadingAction !== null}
                >
                  {loadingAction === 'disable' ? (
                    <Loader2 className="h-5 w-5 animate-spin" />
                  ) : (
                    <PowerOff className="h-5 w-5" />
                  )}
                  <div className="text-left">
                    <p className="font-medium">{t('nodeDrawer.disableNode')}</p>
                    <p className="text-xs text-muted-foreground">{t('nodeDrawer.disableNodeDesc')}</p>
                  </div>
                </Button>

                <Button
                  className="w-full justify-start gap-3 h-12 text-destructive hover:text-destructive"
                  variant="secondary"
                  onClick={() => handleAction('remove')}
                  disabled={loadingAction !== null}
                >
                  {loadingAction === 'remove' ? (
                    <Loader2 className="h-5 w-5 animate-spin" />
                  ) : (
                    <Trash2 className="h-5 w-5" />
                  )}
                  <div className="text-left">
                    <p className="font-medium">{t('nodeDrawer.removeNode')}</p>
                    <p className="text-xs text-muted-foreground">{t('nodeDrawer.removeNodeDesc')}</p>
                  </div>
                </Button>
              </div>
            </TabsContent>
          </Tabs>
        </SheetContent>
      </Sheet>

      {/* Confirm Dialog */}
      <AlertDialog open={!!confirmAction} onOpenChange={(open) => !open && setConfirmAction(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {confirmAction === 'blacklist' ? t('nodeDrawer.blacklistNode') : t('nodeDrawer.removeNode')}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {confirmAction === 'blacklist'
                ? t('nodeDrawer.blacklistConfirm', { name: node.name })
                : t('nodeDrawer.removeConfirm', { name: node.name })
              }
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('common.cancel')}</AlertDialogCancel>
            <AlertDialogAction onClick={() => executeAction(confirmAction!)}>
              {t('common.confirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
