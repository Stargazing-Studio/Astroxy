'use client'

import { ClientSnippets } from '@/components/client-snippets'

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { AppShell } from '@/components/app-shell'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { Badge } from '@/components/ui/badge'
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  CardAction,
} from '@/components/ui/card'
import { Label } from '@/components/ui/label'
import { Checkbox } from '@/components/ui/checkbox'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { useFetch } from '@/hooks/use-fetch'
import { api, ApiError } from '@/lib/api'
import {
  DistributeResult,
  DistributeStats,
  ProxyNode,
  Source,
} from '@/lib/types'
import { toast } from 'sonner'
import { useI18n } from '@/lib/i18n'
import { useAuth } from '@/lib/auth-context'
import { ScenarioSelect } from '@/components/scenario-select'
import { ProbeViewSelect } from '@/components/probe-view-select'
import { SelectionSelect } from '@/components/selection-select'
import { NameTemplateField } from '@/components/name-template-field'
import { ExitSelection } from '@/components/exit-selection'
import {
  Download,
  RefreshCw,
  Send,
  Layers,
  Gauge,
  Loader2,
  Share2,
  Copy,
} from 'lucide-react'

// The seven output formats /api/distribute accepts. json is the in-browser
// inspection format (returned to the table); the other six are subscription
// files the backend renders with content-disposition attachment.
type FormatKey = 'json' | 'clash' | 'v2ray' | 'plain' | 'surge' | 'quantumult' | 'loon' | 'sing-box' | 'mihomo'

const FORMAT_OPTIONS: { value: FormatKey; labelKey: string }[] = [
  { value: 'json', labelKey: 'distribute.formatJson' },
  { value: 'clash', labelKey: 'distribute.formatClash' },
  { value: 'mihomo', labelKey: 'distribute.formatMihomo' },
  { value: 'sing-box', labelKey: 'distribute.formatSingBox' },
  { value: 'v2ray', labelKey: 'distribute.formatV2ray' },
  { value: 'plain', labelKey: 'distribute.formatPlain' },
  { value: 'surge', labelKey: 'distribute.formatSurge' },
  { value: 'quantumult', labelKey: 'distribute.formatQuantumult' },
  { value: 'loon', labelKey: 'distribute.formatLoon' },
]

const STRATEGY_OPTIONS: { value: string; labelKey: string }[] = [
  { value: 'round-robin', labelKey: 'distribute.strategyRoundRobin' },
  { value: 'random', labelKey: 'distribute.strategyRandom' },
  { value: 'least-latency', labelKey: 'distribute.strategyLeastLatency' },
  { value: 'least-connections', labelKey: 'distribute.strategyLeastConnections' },
  { value: 'weighted', labelKey: 'distribute.strategyWeighted' },
]

const TIER_OPTIONS = ['ultrafast', 'fast', 'medium', 'slow', 'auto'] as const
const ANON_OPTIONS = ['transparent', 'anonymous', 'elite', 'unknown'] as const

// File extension per format, used for the <a download> attribute so json
// (which the server returns inline) still downloads as a file.
const FORMAT_EXT: Record<FormatKey, string> = {
  mihomo: 'yaml',
  'sing-box': 'json',
  json: 'json',
  clash: 'yaml',
  v2ray: 'txt',
  plain: 'txt',
  surge: 'conf',
  quantumult: 'conf',
  loon: 'conf',
}

function downloadFile(text: string, filename: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'text/plain;charset=utf-8' }))
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export default function DistributePage() {
  const { role } = useAuth()
  const canEdit = role === 'admin' || role === 'operator'
  const { t } = useI18n()

  // Form state. "any" sentinel values are omitted from the query so the
  // request stays clean and the backend applies no filter for that field.
  const [count, setCount] = useState<string>('5')
  const [strategy, setStrategy] = useState<string>('round-robin')
  const [country, setCountry] = useState<string>('any')
  const [selectionID, setSelectionID] = useState('')
  const [nameTemplate, setNameTemplate] = useState('')
  const [scenario, setScenario] = useState('')
  const [probeView, setProbeView] = useState('local')
  const [uniqueExit, setUniqueExit] = useState(false)
  const [unknownExit, setUnknownExit] = useState(false)
  const [tier, setTier] = useState<string>('any')
  const [anonymity, setAnonymity] = useState<string>('any')
  const [source, setSource] = useState<string>('any')
  const [format, setFormat] = useState<FormatKey>('json')
  const countValid = /^\d+$/.test(count) && Number(count) >= 1 && Number(count) <= 500

  // Fetch result (the in-browser inspected set) + selection. A fresh fetch
  // clears the selection since the node set changed.
  const [result, setResult] = useState<DistributeResult | null>(null)
  const [selectedNodes, setSelectedNodes] = useState<string[]>([])
  const [fetching, setFetching] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const [downloading, setDownloading] = useState(false)
  const requestController = useRef<AbortController | null>(null)
  const mounted = useRef(true)
  const refreshPending = useRef(false)
  const [showLinks, setShowLinks] = useState(false)
  const [manualCopy, setManualCopy] = useState<string | null>(null)
  const linksInput = useRef<HTMLTextAreaElement>(null)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false; requestController.current?.abort() }
  }, [])

  // Stats + sources are auto-polled so the filter dropdowns and the overview
  // panel stay current as the pool changes.
  const statsFetch = useFetch<DistributeStats>((signal) => api.distribute.stats(signal, probeView === 'local' ? undefined : probeView), [probeView], {
    pollMs: 30000,
  })
  const sourcesFetch = useFetch<Source[]>((signal) => api.sources.list(signal), [], {
    pollMs: 30000,
  })

  const stats = statsFetch.data
  const nodes_ = result?.nodes ?? []
  const selected = nodes_.filter(node => selectedNodes.includes(node.id))
  const unavailableSelected = selected.filter(node => node.status !== 'healthy').length
  const missingLinks = selected.filter(node => node.status === 'healthy' && !node.uri).length
  const selectedLinks = selected.filter(node => node.status === 'healthy' && node.uri).map(node => node.uri!).join('\n')
  const copySelected = async () => {
    try {
      await navigator.clipboard.writeText(selectedLinks)
      if (!mounted.current || linksInput.current?.value !== selectedLinks) return
      setManualCopy(null)
      toast.success(t('subscriptions.copied'))
    } catch {
      if (!mounted.current || linksInput.current?.value !== selectedLinks) return
      setManualCopy(selectedLinks)
      linksInput.current?.focus()
      linksInput.current?.select()
    }
  }

  // Country options from stats.byCountry, sorted by count desc.
  const countryOptions = useMemo(() => {
    if (!stats?.byCountry) return [] as string[]
    return Object.entries(stats.byCountry)
      .sort((a, b) => b[1] - a[1])
      .map(([c]) => c)
  }, [stats])

  // Stats-panel breakdowns (mirror the subscriptions overview layout).
  const protocolEntries = useMemo(() => {
    if (!stats?.byProtocol) return [] as { name: string; count: number }[]
    return Object.entries(stats.byProtocol)
      .sort((a, b) => b[1] - a[1])
      .map(([name, count]) => ({ name, count }))
  }, [stats])
  const maxProtocol = protocolEntries.length
    ? Math.max(...protocolEntries.map((s) => s.count))
    : 0

  const topCountries = useMemo(() => {
    if (!stats?.byCountry) return [] as { name: string; count: number }[]
    return Object.entries(stats.byCountry)
      .sort((a, b) => b[1] - a[1])
      .slice(0, 5)
      .map(([name, count]) => ({ name, count }))
  }, [stats])

  const tierEntries = useMemo(() => {
    if (!stats?.byTier) return [] as { name: string; count: number }[]
    return TIER_OPTIONS.filter((k) => stats.byTier[k] != null).map((name) => ({
      name,
      count: stats.byTier[name],
    }))
  }, [stats])

  // Build the query params the backend expects, omitting "any"/empty so the
  // default request stays clean.
  const buildParams = useCallback(
    () => ({
      selection_id: selectionID || undefined,
    name_template: nameTemplate || undefined,
    unique_exit_ip: uniqueExit || undefined,
      unknown_exit_ip: uniqueExit && unknownExit ? 'include' as const : undefined,
      probe_view: probeView === 'local' ? undefined : probeView,
      scenario: scenario || undefined,
      count: Number(count),
      strategy,
      country: country !== 'any' ? country : undefined,
      tier: tier !== 'any' ? tier : undefined,
      anonymity: anonymity !== 'any' ? anonymity : undefined,
      sourceId: source !== 'any' ? source : undefined,
    }),
    [selectionID, nameTemplate, scenario, uniqueExit, unknownExit, probeView, count, strategy, country, tier, anonymity, source],
  )

  const handleFetch = useCallback(async () => {
    if (!countValid || fetching || refreshing || downloading || requestController.current || refreshPending.current) return
    const controller = new AbortController()
    requestController.current = controller
    setFetching(true)
    try {
      const res = await api.distribute.get(buildParams(), controller.signal)
      if (controller.signal.aborted) return
      setResult(res)
      setSelectedNodes([])
      setShowLinks(false)
      setManualCopy(null)
    } catch (err) {
      if (controller.signal.aborted) return
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('distribute.fetchFailed')
      toast.error(t('distribute.fetchFailed'), { description: msg })
    } finally {
      requestController.current = null
      if (!controller.signal.aborted) setFetching(false)
    }
  }, [buildParams, countValid, fetching, refreshing, downloading, t])

  const handleDownload = useCallback(async (fmt: FormatKey) => {
    if (!countValid || downloading || fetching || refreshing || requestController.current || refreshPending.current) return
    const controller = new AbortController()
    requestController.current = controller
    setDownloading(true)
    try {
      const text = await api.distribute.download({ ...buildParams(), format: fmt }, controller.signal)
      if (controller.signal.aborted) return
      if (!text.trim()) throw new Error(t('distribute.noMatches'))
      downloadFile(text, `astroxy-distributed.${FORMAT_EXT[fmt]}`)
    } catch (err) {
      if (controller.signal.aborted) return
      toast.error(t('distribute.downloadFailed'), { description: err instanceof Error ? err.message : undefined })
    } finally {
      requestController.current = null
      if (!controller.signal.aborted) setDownloading(false)
    }
  }, [buildParams, countValid, downloading, fetching, refreshing, t])

  const handleSelectNode = (id: string) => {
    setSelectedNodes((prev) =>
      prev.includes(id) ? prev.filter((n) => n !== id) : [...prev, id],
    )
  }

  const handleSelectAll = () => {
    if (nodes_.every((node) => selectedNodes.includes(node.id))) {
      setSelectedNodes([])
    } else {
      setSelectedNodes(nodes_.map((n) => n.id))
    }
  }

  const handleRefreshSelected = useCallback(async () => {
    if (result?.healthView) return
    if (!canEdit || refreshing || fetching || downloading || refreshPending.current || requestController.current) return
    if (selectedNodes.length === 0) {
      toast.error(t('distribute.refreshError'))
      return
    }
    setRefreshing(true)
    refreshPending.current = true
    try {
      const res = await api.distribute.refresh(selectedNodes)
      if (!mounted.current) return
      // Merge refreshed nodes back into the result set by id, preserving
      // order. Nodes that vanished from the store are dropped.
      const byId = new Map(res.nodes.map((n) => [n.id, n]))
      const failed = new Set(res.errors?.map((e) => e.id))
      const merged = nodes_
        .map((n) => byId.get(n.id) ?? n)
        .filter((n) => byId.has(n.id) || failed.has(n.id) || !selectedNodes.includes(n.id))
      setResult((prev) => (prev ? { ...prev, nodes: merged } : prev))
      const visibleIds = new Set(merged.map((node) => node.id))
      setSelectedNodes((prev) => prev.filter((id) => visibleIds.has(id)))
      if (res.errors?.length) {
        toast.error(t('distribute.refreshFailed'), { description: res.errors.map((e) => `${e.id}: ${e.error}`).join('; ') })
      } else {
        toast.success(t('distribute.refreshComplete'), {
          description: t('distribute.refreshSummary', { count: res.refreshed, healthy: res.nodes.filter(node => node.status === 'healthy').length }),
        })
      }
      statsFetch.refresh()
    } catch (err) {
      if (!mounted.current) return
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('distribute.refreshFailed')
      toast.error(t('distribute.refreshFailed'), { description: msg })
    } finally {
      refreshPending.current = false
      if (mounted.current) setRefreshing(false)
    }
  }, [result?.healthView, canEdit, refreshing, fetching, downloading, selectedNodes, nodes_, t, statsFetch])

  const allSelected = nodes_.length > 0 && nodes_.every((node) => selectedNodes.includes(node.id))

  return (
    <AppShell title={t('nav.distribute')} subtitle={t('distribute.subtitle')}>
      <div className="space-y-6 animate-fade-in">
        {/* Distribution request form */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center gap-3 border-b border-border pb-4">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-primary/10">
              <Send className="h-5 w-5 text-primary" />
            </div>
            <div>
              <CardTitle className="text-sm font-semibold text-foreground">
                {t('distribute.formTitle')}
              </CardTitle>
              <p className="text-xs text-muted-foreground">
                {t('distribute.formDesc')}
              </p>
            </div>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
              {/* Count */}
              <div className="space-y-1.5">
                <Label htmlFor="distribute-count" className="text-xs text-muted-foreground">
                  {t('distribute.count')}
                </Label>
                <Input
                  id="distribute-count"
                  type="number"
                  min={1}
                  max={500}
                  step={1}
                  aria-invalid={!countValid}
                  aria-describedby="distribute-count-hint"
                  value={count}
                  onChange={(e) => setCount(e.target.value)}
                  className="h-9"
                />
                <p id="distribute-count-hint" className={countValid ? 'text-sm text-muted-foreground' : 'text-sm text-destructive'}>
                  {t('distribute.countHint')}
                </p>
              </div>

              {/* Strategy */}
              <div className="space-y-1.5">
                <Label htmlFor="distribute-strategy" className="text-xs text-muted-foreground">
                  {t('distribute.strategy')}
                </Label>
                <Select value={strategy} onValueChange={setStrategy}>
                  <SelectTrigger id="distribute-strategy" className="h-9 w-full">
                    <SelectValue placeholder={t('distribute.strategy')} />
                  </SelectTrigger>
                  <SelectContent>
                    {STRATEGY_OPTIONS.map((s) => (
                      <SelectItem key={s.value} value={s.value}>
                        {t(s.labelKey)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              {/* Format */}
              <div className="space-y-1.5">
                <Label htmlFor="distribute-format" className="text-xs text-muted-foreground">
                  {t('distribute.format')}
                </Label>
                <Select value={format} onValueChange={(v) => setFormat(v as FormatKey)}>
                  <SelectTrigger id="distribute-format" className="h-9 w-full">
                    <SelectValue placeholder={t('distribute.format')} />
                  </SelectTrigger>
                  <SelectContent>
                    {FORMAT_OPTIONS.map((f) => (
                      <SelectItem key={f.value} value={f.value}>
                        {t(f.labelKey)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              {/* Country */}
                <ProbeViewSelect value={probeView} disabled={fetching || refreshing || downloading} onChange={value => { setProbeView(value); setResult(null); setSelectedNodes([]); setShowLinks(false) }} />
              <div className="space-y-1.5">
                <Label htmlFor="distribute-country" className="text-xs text-muted-foreground">
                  {t('distribute.country')}
                </Label>
                <Select value={country} onValueChange={setCountry}>
                  <SelectTrigger id="distribute-country" className="h-9 w-full">
                    <SelectValue placeholder={t('distribute.country')} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="any">{t('distribute.anyCountry')}</SelectItem>
                    {countryOptions.map((c) => (
                      <SelectItem key={c} value={c}>
                        {c}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              {/* Tier */}
              <div className="space-y-1.5">
                <Label htmlFor="distribute-tier" className="text-xs text-muted-foreground">
                  {t('distribute.tier')}
                </Label>
                <Select value={tier} onValueChange={setTier}>
                  <SelectTrigger id="distribute-tier" className="h-9 w-full">
                    <SelectValue placeholder={t('distribute.tier')} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="any">{t('distribute.anyTier')}</SelectItem>
                    {TIER_OPTIONS.map((tierValue) => (
                      <SelectItem key={tierValue} value={tierValue}>
                        {t(`tier.${tierValue}`)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              {/* Anonymity */}
              <div className="space-y-1.5">
                <Label htmlFor="distribute-anonymity" className="text-xs text-muted-foreground">
                  {t('distribute.anonymity')}
                </Label>
                <Select value={anonymity} onValueChange={setAnonymity}>
                  <SelectTrigger id="distribute-anonymity" className="h-9 w-full">
                    <SelectValue placeholder={t('distribute.anonymity')} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="any">{t('distribute.anyAnon')}</SelectItem>
                    <SelectItem value="transparent">{t('distribute.anonTransparent')}</SelectItem>
                    <SelectItem value="anonymous">{t('distribute.anonAnonymous')}</SelectItem>
                    <SelectItem value="elite">{t('distribute.anonElite')}</SelectItem>
                    <SelectItem value="unknown">{t('distribute.anonUnknown')}</SelectItem>
                  </SelectContent>
                </Select>
              </div>

              {/* Source */}
              <div className="space-y-1.5 sm:col-span-2">
                <Label htmlFor="distribute-source" className="text-xs text-muted-foreground">
                  {t('distribute.source')}
                </Label>
                <Select value={source} onValueChange={setSource}>
                  <SelectTrigger id="distribute-source" className="h-9 w-full">
                    <SelectValue placeholder={t('distribute.source')} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="any">{t('distribute.anySource')}</SelectItem>
                    {sourcesFetch.data?.map((s) => (
                      <SelectItem key={s.id} value={s.id}>
                        {s.name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {sourcesFetch.error && (
                  <div role="alert" className="text-sm text-destructive">
                    <p>{t('common.loadFailed')}: {sourcesFetch.error}</p>
                    <Button variant="outline" size="sm" className="mt-2" onClick={() => sourcesFetch.refresh()}>{t('common.retry')}</Button>
                  </div>
                )}
              </div>
            </div>

            {/* Action buttons */}
            <div className="flex flex-wrap items-center gap-2 pt-1">
              <Button
                className="gap-2"
                onClick={handleFetch}
                disabled={!countValid || fetching || refreshing || downloading}
              >
                {fetching ? (
                  <Loader2 className="h-4 w-4 animate-spin" />
                ) : (
                  <Share2 className="h-4 w-4" />
                )}
                {fetching ? t('distribute.fetching') : t('distribute.fetch')}
              </Button>
              <Button
                variant="outline"
                className="gap-2"
                disabled={!countValid || downloading || fetching || refreshing} onClick={() => handleDownload(format)}
              >
                <Download className="h-4 w-4" />
                {t('distribute.download')}
              </Button>
              <Button
                variant="ghost"
                size="sm"
                className="h-9 gap-2"
                onClick={() => statsFetch.refresh()}
                disabled={statsFetch.loading}
              >
                {statsFetch.loading ? (
                  <Loader2 className="h-4 w-4 animate-spin" />
                ) : (
                  <RefreshCw className="h-4 w-4" />
                )}
                {t('common.refresh')}
              </Button>
            </div>
            <p className="text-sm text-muted-foreground">{t('distribute.downloadScope')}</p>
            <ScenarioSelect value={scenario} options={stats?.scenarios} onChange={setScenario} disabled={fetching || refreshing || downloading} />
            <SelectionSelect value={selectionID} onChange={setSelectionID} groupsOnly />
            <NameTemplateField value={nameTemplate} onChange={setNameTemplate} />
            <ExitSelection unique={uniqueExit} unknown={unknownExit} onUnique={setUniqueExit} onUnknown={setUnknownExit} disabled={fetching || refreshing || downloading} />
            {result && <p className="text-sm text-muted-foreground">{t('exitSelection.counts', { returned: result.returned ?? result.nodes.length, known: result.uniqueExitIPs ?? '—', unknown: result.unknownExitIPs ?? '—' })}</p>}
          </CardContent>
        </Card>

        {/* Selected nodes table */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-wrap items-center justify-between gap-3 border-b border-border pb-4">
            <div className="flex min-w-0 items-center gap-3">
              <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-primary/10">
                <Share2 className="h-5 w-5 text-primary" />
              </div>
              <div>
                <CardTitle className="text-sm font-semibold text-foreground">
                  {t('distribute.resultsTitle')}
                </CardTitle>
                <p className="text-xs text-muted-foreground">
                  {result
                    ? t('distribute.resultsDesc', {
                        count: nodes_.length,
                        healthy: nodes_.filter(node => node.status === 'healthy').length,
                        selected: selected.length,
                      })
                    : t('distribute.statsDesc')}
                </p>
              </div>
            </div>
            <CardAction className="flex max-w-full flex-wrap gap-2">
              <Button variant="outline" size="sm" disabled={selectedNodes.length === 0 || fetching || refreshing || downloading} onClick={() => { setShowLinks(value => !value); setManualCopy(null) }} aria-expanded={showLinks} aria-controls="distributed-links">
                <Share2 className="mr-2 h-4 w-4" />{t('distribute.useSelected')}
              </Button>
              <Button
                variant="outline"
                size="sm"
                className="h-8 gap-2"
                onClick={handleRefreshSelected}
                disabled={!!result?.healthView || !canEdit || refreshing || fetching || downloading || selectedNodes.length === 0}
              >
                {refreshing ? (
                  <Loader2 className="h-4 w-4 animate-spin" />
                ) : (
                  <RefreshCw className="h-4 w-4" />
                )}
                {result?.healthView ? t('probeView.recheck') : refreshing ? t('distribute.refreshing') : t('distribute.refreshSelected')}
              </Button>
            </CardAction>
          </CardHeader>
          <CardContent className="p-0">
            {showLinks && <section id="distributed-links" className="space-y-3 border-b p-5">
              <Label htmlFor="distributed-link-text">{t('distribute.selectedLinks')}</Label>
              <p className="text-sm text-muted-foreground">{t('distribute.linkCounts', { count: selected.length - unavailableSelected - missingLinks, unavailable: unavailableSelected, unsupported: missingLinks })}</p>
              <Textarea id="distributed-link-text" ref={linksInput} readOnly value={selectedLinks} onFocus={event => event.target.select()} className="min-h-28 font-mono text-sm" />
              <p className="text-sm text-muted-foreground">{t('distribute.useHint')}</p>
              {manualCopy === selectedLinks && !!selectedLinks && <p role="status" className="text-sm">{t('subscriptions.manualCopy')}</p>}
              <div className="flex flex-wrap gap-2">
                <Button variant="outline" disabled={!selectedLinks || refreshing || fetching} onClick={copySelected}><Copy className="mr-2 h-4 w-4" />{t('common.copy')}</Button>
                <Button variant="outline" disabled={!selectedLinks || refreshing || fetching} onClick={() => downloadFile(selectedLinks, 'astroxy-selected-proxies.txt')}><Download className="mr-2 h-4 w-4" />{t('distribute.downloadSelected')}</Button>
              </div>
            </section>}
            {fetching && !result ? (
              <div className="p-5">
                <Skeleton className="h-24 w-full" />
              </div>
            ) : nodes_.length === 0 ? (
              <div className="flex flex-col items-center justify-center px-5 py-10 text-center">
                <Share2 className="h-8 w-8 text-muted-foreground" />
                <p className="mt-3 text-sm font-medium text-foreground">
                  {t(result ? 'distribute.noMatches' : 'distribute.noResults')}
                </p>
              </div>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-[40px] pl-5">
                      <Checkbox
                        checked={allSelected ? true : selectedNodes.length > 0 ? 'indeterminate' : false}
                        disabled={fetching || refreshing || downloading}
                        onCheckedChange={() => handleSelectAll()}
                        aria-label={t('common.all')}
                      />
                    </TableHead>
                    <TableHead>{t('distribute.nodeSelected')}</TableHead>
                    <TableHead>{t('common.protocol')}</TableHead>
                    <TableHead>{t('common.country')}</TableHead>
                    <TableHead>{t('common.status')}</TableHead>
                    <TableHead className="pr-5 text-right">{t('common.latency')}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {nodes_.map((node: ProxyNode) => {
                    const checked = selectedNodes.includes(node.id)
                    return (
                      <TableRow key={node.id} data-state={checked ? 'selected' : undefined}>
                        <TableCell className="pl-5">
                          <Checkbox
                            checked={checked}
                            disabled={fetching || refreshing || downloading}
                            onCheckedChange={() => handleSelectNode(node.id)}
                            aria-label={node.name}
                          />
                        </TableCell>
                        <TableCell className="font-medium text-foreground">
                          {node.name}
                        </TableCell>
                        <TableCell className="font-mono text-xs text-muted-foreground">
                          {node.protocol}
                        </TableCell>
                        <TableCell className="text-xs text-muted-foreground">
                          {node.countryCode || node.country || t('common.unknown')}
                        </TableCell>
                        <TableCell>
                          <StatusBadge status={node.status} size="sm" />
                        </TableCell>
                        <TableCell className="pr-5 text-right font-mono text-xs text-muted-foreground">
                          {node.latency}ms
                        </TableCell>
                      </TableRow>
                    )
                  })}
                </TableBody>
              </Table>
            )}
          </CardContent>
        </Card>
        {/* Available pool stats */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center gap-3 border-b border-border pb-4">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-chart-5/10">
              <Gauge className="h-5 w-5 text-chart-5" />
            </div>
            <div>
              <CardTitle className="text-sm font-semibold text-foreground">
                {t('distribute.statsTitle')}
              </CardTitle>
              <p className="text-xs text-muted-foreground">
                {t('distribute.statsDesc')}
              </p>
            </div>
          </CardHeader>
          <CardContent className="p-5">
            {statsFetch.loading && !stats ? (
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                {Array.from({ length: 4 }).map((_, i) => (
                  <Skeleton key={i} className="h-24 w-full" />
                ))}
              </div>
            ) : statsFetch.error ? (
              <p className="text-sm text-destructive">
                {t('distribute.statsFailed')}: {statsFetch.error}
              </p>
            ) : stats ? (
              <div className="space-y-6">
                <div className="flex items-center gap-3">
                  <div className="flex h-12 w-12 items-center justify-center rounded-xl bg-primary/10">
                    <Layers className="h-6 w-6 text-primary" />
                  </div>
                  <div>
                    <p className="text-xs uppercase text-muted-foreground">
                      {t('distribute.totalAvailable')}
                    </p>
                    <p className="text-2xl font-semibold text-foreground">
                      {stats.totalAvailable}
                    </p>
                  </div>
                </div>

                <div className="grid grid-cols-1 gap-6 lg:grid-cols-3">
                  {/* By protocol */}
                  <div className="space-y-2">
                    <p className="text-xs font-medium text-muted-foreground">
                      {t('distribute.byProtocol')}
                    </p>
                    {protocolEntries.length ? (
                      <div className="space-y-1.5">
                        {protocolEntries.map((s) => (
                          <div key={s.name} className="flex items-center gap-2">
                            <span className="w-16 shrink-0 text-xs font-mono text-foreground">
                              {s.name}
                            </span>
                            <div className="h-2 flex-1 overflow-hidden rounded-full bg-muted">
                              <div
                                className="h-full rounded-full bg-primary"
                                style={{
                                  width: `${maxProtocol ? Math.max(4, Math.round((s.count / maxProtocol) * 100)) : 0}%`,
                                }}
                              />
                            </div>
                            <span className="w-8 shrink-0 text-right text-xs text-muted-foreground">
                              {s.count}
                            </span>
                          </div>
                        ))}
                      </div>
                    ) : (
                      <p className="text-xs text-muted-foreground">{t('common.none')}</p>
                    )}
                  </div>

                  {/* By country top 5 */}
                  <div className="space-y-2">
                    <p className="text-xs font-medium text-muted-foreground">
                      {t('distribute.byCountry')}
                    </p>
                    {topCountries.length ? (
                      <div className="flex flex-wrap gap-1.5">
                        {topCountries.map((c) => (
                          <Badge key={c.name} variant="secondary" className="gap-1">
                            {c.name}
                            <span className="text-[10px] text-muted-foreground">
                              {c.count}
                            </span>
                          </Badge>
                        ))}
                      </div>
                    ) : (
                      <p className="text-xs text-muted-foreground">{t('common.none')}</p>
                    )}
                  </div>

                  {/* By tier */}
                  <div className="space-y-2">
                    <p className="text-xs font-medium text-muted-foreground">
                      {t('distribute.byTier')}
                    </p>
                    {tierEntries.length ? (
                      <div className="flex flex-wrap gap-1.5">
                        {tierEntries.map((c) => (
                          <Badge key={c.name} variant="outline" className="gap-1">
                            {t(`tier.${c.name}`)}
                            <span className="text-[10px] text-muted-foreground">
                              {c.count}
                            </span>
                          </Badge>
                        ))}
                      </div>
                    ) : (
                      <p className="text-xs text-muted-foreground">{t('common.none')}</p>
                    )}
                  </div>
                </div>
              </div>
            ) : (
              <p className="text-sm text-muted-foreground">{t('common.none')}</p>
            )}
          </CardContent>
        </Card>


      </div>
      <ClientSnippets />
    </AppShell>
  )
}
