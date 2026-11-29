'use client'

import { Hint } from '@/components/ui/hint'
import { Disclosure, DisclosureTitle } from '@/components/ui/disclosure'
import { useEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Sheet, SheetContent, SheetHeader, SheetTitle, SheetDescription } from '@/components/ui/sheet'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { StatusBadge } from '@/components/status-badge'
import { ProbeObservationDetails } from '@/components/probe-observation'
import { ScenarioResults } from '@/components/scenario-results'
import { NodeMetadataEditor } from './node-metadata-editor'
import { RelayEditor } from './relay-editor'
import { ProxyPlayground } from './proxy-playground'
import { QualityBadge } from '@/components/quality-badge'
import { NodeCapabilities } from './node-capabilities'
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
  readOnly?: boolean
  node: ProxyNode | null
  open: boolean
  onClose: () => void
  onChanged?: () => void
}

type ActionType = 'probe' | 'blacklist' | 'remove' | 'enable' | 'disable'

export function NodeDrawer(props: NodeDrawerProps) {
  if (!props.open || !props.node) return null
  return <NodeDetails key={props.node.id} {...props} node={props.node} />
}

function NodeDetails({ node: initialNode, open, onClose, onChanged, readOnly = false }: NodeDrawerProps & { node: ProxyNode }) {
  const { t, locale } = useI18n()
  const [activeTab, setActiveTab] = useState('overview')
  const [confirmAction, setConfirmAction] = useState<ActionType | null>(null)
  const [loadingAction, setLoadingAction] = useState<ActionType | null>(null)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  const detail = useFetch<ProxyNode>(
    (signal) => api.nodes.get(initialNode.id, signal),
    [initialNode.id],
  )
  const node = detail.data || initialNode


  const eventsFetch = useFetch<HealthEvent[]>(
    (signal) => activeTab === 'timeline' ? api.events.list(100, signal) : Promise.resolve([]),
    [node.id, activeTab === 'timeline'],
  )

  const regional = useFetch(
    (signal) => api.probes.matrix({ node_id: node.id }, signal),
    [node.id, activeTab === 'regions'],
    { skipInitial: activeTab !== 'regions' },
  )

  const actionsDisabled = readOnly || loadingAction !== null || detail.loading || !!detail.error

  const successRate =
    node.successCount + node.failureCount > 0
      ? Math.round((node.successCount / (node.successCount + node.failureCount)) * 100)
      : null
  const fwdSuccess = node.forwardSuccessCount ?? 0
  const fwdFailure = node.forwardFailureCount ?? 0
  const forwardRate =
    fwdSuccess + fwdFailure > 0
      ? Math.round((fwdSuccess / (fwdSuccess + fwdFailure)) * 100)
      : null
  const hasForwardHistory = fwdSuccess + fwdFailure > 0

  // Filter timeline events for this node (match by name or id).
  const nodeEvents = (eventsFetch.data || [])
    .filter((e) => e.nodeId ? e.nodeId === node.id : e.nodeName === node.name)
    .slice(0, 10)

  const handleCopyUri = async () => {
    const uri = node.uri
    if (!uri) {
      toast.error(t('nodes.uriUnavailable'))
      return
    }
    try {
      await navigator.clipboard.writeText(uri)
      toast.success(t('nodeDrawer.uriCopied'))
    } catch {
      toast.error(t('nodeDrawer.uriCopyFailed'))
    }
  }

  const handleAction = async (action: ActionType) => {
    if (actionsDisabled) return
    if (action === 'remove' || action === 'blacklist') {
      setConfirmAction(action)
      return
    }
    executeAction(action)
  }

  const executeAction = async (action: ActionType) => {
    if (actionsDisabled) return
    setLoadingAction(action)

    try {
      if (action === 'probe') {
        const res = await api.nodes.probe(node.id)
        if (mounted.current) await detail.refresh()
        if (res.healthy) {
          toast.success(t('nodeDrawer.probeCompleted'), {
            description: t('nodeDrawer.probeHealthy', { name: node.name, latency: res.latency }),
          })
        } else {
          toast.error(t('nodesTable.probeFailed'), {
            description: res.error || t('nodeDrawer.probeNoResponse', { name: node.name }),
          })
        }
      } else if (action === 'blacklist') {
        const updated = await api.nodes.blacklist(node.id)
        if (mounted.current) detail.setData(updated)
        toast.success(t('nodeDrawer.blacklistedTitle'), { description: t('nodeDrawer.blacklistedDesc', { name: node.name }) })
      } else if (action === 'remove') {
        await api.nodes.remove(node.id)
        toast.success(t('nodeDrawer.removedTitle'), { description: t('nodeDrawer.removedDesc', { name: node.name }) })
      } else if (action === 'enable') {
        const updated = await api.nodes.enable(node.id)
        if (mounted.current) detail.setData(updated)
        toast.success(t('nodeDrawer.enabledTitle'), { description: t('nodeDrawer.enabledDesc', { name: node.name }) })
      } else if (action === 'disable') {
        const updated = await api.nodes.disable(node.id)
        if (mounted.current) detail.setData(updated)
        toast.success(t('nodeDrawer.disabledTitle'), { description: t('nodeDrawer.disabledDesc', { name: node.name }) })
      }
      onChanged?.()
      if (mounted.current) {
        setConfirmAction(null)
        if (action === 'remove') onClose()
      }
    } catch (err) {
      if (action === 'probe' && mounted.current) {
        await detail.refresh()
        onChanged?.()
      }
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('nodeDrawer.actionFailed')
      toast.error(t('nodeDrawer.actionFailed'), { description: msg })
    } finally {
      if (mounted.current) setLoadingAction(null)
    }

  }

  return (
    <>
      <Sheet open={open} onOpenChange={(next) => { if (!next) onClose() }}>
        <SheetContent className="w-full max-w-full overflow-y-auto border-l border-border bg-card p-0 sm:max-w-[520px]">
          <SheetHeader className="shrink-0 border-b border-border bg-card px-4 py-4 pr-12 sm:px-6 sm:pr-12">
            <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
              <div className="flex min-w-0 flex-1 items-center gap-3">
                <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg bg-muted">
                  <Globe className="h-5 w-5 text-muted-foreground" />
                </div>
                <div className="min-w-0">
                  <SheetTitle className="break-words text-lg font-semibold text-foreground">
                    {node.name}
                  </SheetTitle>
                  <SheetDescription className="text-sm text-muted-foreground">
                    {node.protocol} · {node.country || node.countryCode || '-'}
                  </SheetDescription>
                </div>
              </div>
              <div className="flex items-center gap-2 pl-[52px] sm:pl-0">
                <StatusBadge status={node.status} />
                <Button variant="ghost" size="icon" className="h-8 w-8" disabled={!node.uri} aria-label={t('nodeDrawer.copyUri')} onClick={handleCopyUri}>
                  <Copy className="h-4 w-4" />
                </Button>
              </div>
            </div>
          </SheetHeader>

          {detail.error && (
            <div role="alert" className="mx-4 rounded-lg border border-destructive/40 p-4 text-sm sm:mx-6">
              <p>{t('nodeDrawer.loadFailed', { msg: detail.error })}</p>
              <Button variant="outline" size="sm" className="mt-3" onClick={() => detail.refresh()}>{t('common.retry')}</Button>
            </div>
          )}

          {/* Tabs */}
          <Tabs value={activeTab} onValueChange={setActiveTab} className="flex-1">
            <div className="sticky top-0 z-10 border-b border-border bg-card/95 px-6 backdrop-blur-sm">
              <TabsList className="h-auto w-full flex-wrap justify-start gap-x-4 gap-y-0 rounded-none bg-transparent p-0">
                <TabsTrigger
                  value="overview"
                  className="h-10 rounded-none border-b-2 border-transparent px-0 pb-3 pt-3 data-[state=active]:border-primary data-[state=active]:bg-transparent"
                >
                  {t('nodeDrawer.tabOverview')}
                </TabsTrigger>
                <TabsTrigger value="regions" className="h-10 shrink-0 rounded-none border-b-2 border-transparent px-0 pb-3 pt-3 data-[state=active]:border-primary data-[state=active]:bg-transparent">{t('probes.compare')}</TabsTrigger>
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
                {!readOnly && <TabsTrigger value="request" className="h-10 shrink-0 rounded-none border-b-2 border-transparent px-0 pb-3 pt-3 data-[state=active]:border-primary data-[state=active]:bg-transparent">{t('playground.title')}</TabsTrigger>}
              </TabsList>
            </div>

            {!readOnly && <TabsContent value="request" className="mt-0 p-6"><ProxyPlayground key={node.id} nodeId={node.id} /></TabsContent>}
            {/* Overview Tab */}
            <TabsContent value="overview" className="mt-0 p-6">
              <div className="space-y-6">
                <div className="space-y-2 text-sm">
                  <p>{t('observation.localLocation')}</p>
                  {node.statusReason && node.statusReason !== node.observation?.skipped && <p>{t(`observation.reasons.${node.statusReason}`)}</p>}
                  <p className="text-muted-foreground">{t('observation.lastCheck')}: {node.lastCheck ? new Date(node.lastCheck).toLocaleString(locale) : '—'}</p>
                  <p className="text-muted-foreground">{t('observation.validUntil')}: {node.healthExpiresAt ? new Date(node.healthExpiresAt).toLocaleString(locale) : '—'}</p>
                  <p className="break-all text-muted-foreground">{t('probes.exitIP')}: {node.egressIP || '—'}</p>
                </div>
                <NodeCapabilities value={node.capabilities} />
                <ScenarioResults value={node.scenarios} />
                {node.stability && <section className="space-y-2 rounded-lg border p-4 text-sm">
                  <h3 className="font-semibold">{t('stability.title')}</h3>
                  {node.stability.samples > 0 ? <>
                    <p>{t('stability.counts', { samples: node.stability.samples, successes: node.stability.successes, transitions: node.stability.transitions })}</p>
                    <p className="text-muted-foreground">{node.stability.since && new Date(node.stability.since).toLocaleString(locale)} – {node.stability.until && new Date(node.stability.until).toLocaleString(locale)}</p>
                  </> : <p>{t('stability.empty')}</p>}
                  <p className="text-muted-foreground">{t('stability.hint')}</p>
                </section>}
                {node.recentForward && <section className="space-y-2 rounded-lg border p-4 text-sm">
                  <h3 className="font-semibold">{t('observation.recentForward')}</h3>
                  <p>{t('observation.recentCounts', { success: node.recentForward.success, failure: node.recentForward.failure, samples: node.recentForward.success + node.recentForward.failure })}</p>
                  <p className="text-muted-foreground">{new Date(node.recentForward.since).toLocaleTimeString(locale)} – {new Date(node.recentForward.until).toLocaleTimeString(locale)}</p>
                  <p className="text-muted-foreground">{t('observation.recentHint')}</p>
                </section>}
                {node.observation && <ProbeObservationDetails observation={node.observation} />}
                {/* Stats grid */}
                <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 sm:gap-4">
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
                      <Hint content={t('nodeDrawer.probeRateHint')}><span tabIndex={0} className="text-xs" >
                        {t('nodeDrawer.successRate')}
                      </span></Hint>
                    </div>
                    <p
                      className={cn(
                        'mt-2 text-xl font-semibold',
                        successRate === null ? 'text-muted-foreground' : successRate >= 90
                          ? 'text-status-healthy'
                          : successRate !== null && successRate >= 70
                            ? 'text-status-pending'
                            : 'text-status-unavailable'
                      )}
                    >
                      {successRate === null ? t('common.unknown') : `${successRate}%`}
                    </p>
                  </div>
                </div>

                {/* Forward success rate — real proxy forwarding from the entry
                    listener, distinct from the probe-survival grid above. */}
                <div className="rounded-lg border border-border bg-card p-4">
                  <div className="flex items-center justify-between">
                    <div className="flex items-center gap-2 text-muted-foreground">
                      <TrendingUp className="h-4 w-4" />
                      <Hint content={t('nodeDrawer.forwardRateHint')}><span tabIndex={0} className="text-xs" >
                        {t('nodeDrawer.forwardRate')}
                      </span></Hint>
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
                      <Hint content={t('quality.labelHint')}><span tabIndex={0} className="text-xs" >
                        {t('quality.label')}
                      </span></Hint>
                    </div>
                    <QualityBadge score={node.ipQualityScore} type={node.ipQualityType} status={node.ipQualityStatus} showScore={false} size="md" />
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
                      <Hint content={node.asOrg || ''}><p tabIndex={0} className="truncate text-foreground" >
                        {node.asOrg || '-'}
                      </p></Hint>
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
                      <span className="text-foreground">{node.discoveries?.length ? node.discoveries.map(source => source.name).join(', ') : node.source || '-'}</span>
                    </div>
                    <div className="flex items-center justify-between py-2 border-b border-border">
                      <span className="text-muted-foreground">{t('nodeDrawer.created')}</span>
                      <span className="text-foreground">{formatRelativeTimeI18n(node.createdAt, locale)}</span>
                    </div>
                    <div className="flex items-center justify-between py-2">
                      <span className="text-muted-foreground">{t('nodeDrawer.id')}</span>
                      <span className="ml-3 break-all text-right font-mono text-xs text-muted-foreground">{node.id}</span>
                    </div>
                  </div>
                </div>
              </div>
            </TabsContent>

            {/* Metrics Tab */}
            <TabsContent value="regions" className="mt-0 space-y-4 p-6">
              <p className="text-sm text-muted-foreground">{t('probes.freshness')}</p>
              {regional.error ? <div role="alert" className="text-sm text-destructive">{regional.error}<Button variant="link" onClick={() => void regional.refresh()}>{t('common.retry')}</Button></div>
                : regional.loading ? <p role="status">{t('common.loading')}</p>
                : !regional.data?.agents.length ? <p className="text-sm">{t('probes.empty')}</p>
                : regional.data.agents.map(agent => {
                  const result = regional.data?.items[0]?.results[agent.id]
                  return <section key={agent.id} className="space-y-2 rounded-lg border p-4 text-sm">
                    <h3 className="font-semibold">{agent.name} · {agent.region || t('probes.noRegion')}</h3>
                    <p>{t(`probes.states.${result?.state ?? 'pending'}`)}</p>
                    <p className="break-all text-muted-foreground">{t('probes.sourceIP')}: {result?.source_ip || agent.source_ip || '—'}</p>
                    <p className="break-all text-muted-foreground">{t('probes.exitIP')}: {result?.egress_ip || '—'}</p>
                    {result?.stale_reason && <p>{t(`probes.staleReasons.${result.stale_reason}`)}</p>}
                    {result?.error && <p className="break-words text-destructive">{result.error}</p>}
                    {result?.observation && <Disclosure><DisclosureTitle className="cursor-pointer py-2">{t('probes.measurementDetails')}</DisclosureTitle><ProbeObservationDetails observation={result.observation} /></Disclosure>}
                    <ScenarioResults value={result?.scenarios} />
                  </section>
                })}
            </TabsContent>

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
                {eventsFetch.error && (
                  <div role="alert" className="rounded-lg border border-destructive/40 p-4 text-sm">
                    <p>{t('nodeDrawer.eventsFailed', { msg: eventsFetch.error })}</p>
                    <Button variant="outline" size="sm" className="mt-3" onClick={() => eventsFetch.refresh()}>{t('common.retry')}</Button>
                  </div>
                )}
                {eventsFetch.loading ? <p className="text-sm text-muted-foreground">{t('common.loading')}</p> : nodeEvents.length > 0 ? (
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
                ) : eventsFetch.error ? null : (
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
              {!readOnly && !detail.loading && <NodeMetadataEditor node={node} onSaved={() => { onChanged?.(); onClose() }} />}
              {!readOnly && <RelayEditor key={node.id} node={node} onSaved={() => { onChanged?.(); onClose() }} />}
              <div className="space-y-4">
                <Button 
                  className="w-full justify-start gap-3 h-12" 
                  variant="secondary"
                  onClick={() => handleAction('probe')}
                  disabled={actionsDisabled}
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
                  disabled={!node.uri}
                >
                  <Copy className="h-5 w-5" />
                  <div className="text-left">
                    <p className="font-medium">{t('nodeDrawer.copyUri')}</p>
                    <p className="text-xs text-muted-foreground">{t(node.uri ? 'nodeDrawer.copyUriDesc' : 'nodes.uriUnavailable')}</p>
                  </div>
                </Button>

                {node.status === 'blacklisted' || node.status === 'disabled' ? (
                  <Button
                    className="w-full justify-start gap-3 h-12"
                    variant="secondary"
                    onClick={() => handleAction('enable')}
                    disabled={actionsDisabled}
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
                    disabled={actionsDisabled}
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
                  disabled={actionsDisabled || node.status === 'disabled'}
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
                  disabled={actionsDisabled}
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
      <AlertDialog open={!!confirmAction} onOpenChange={(next) => { if (!next && !loadingAction) setConfirmAction(null) }}>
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
            <AlertDialogCancel disabled={!!loadingAction}>{t('common.cancel')}</AlertDialogCancel>
            <AlertDialogAction disabled={!!loadingAction} onClick={(event) => { event.preventDefault(); if (confirmAction) void executeAction(confirmAction) }}>
              {t('common.confirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
