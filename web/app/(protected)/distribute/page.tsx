'use client'

import { useCallback, useMemo, useState } from 'react'
import { AppShell } from '@/components/app-shell'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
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
import { getSession } from '@/lib/session'
import { toast } from 'sonner'
import { useI18n } from '@/lib/i18n'
import {
  Download,
  RefreshCw,
  Send,
  Layers,
  Gauge,
  Loader2,
  Share2,
} from 'lucide-react'

// The seven output formats /api/distribute accepts. json is the in-browser
// inspection format (returned to the table); the other six are subscription
// files the backend renders with content-disposition attachment.
type FormatKey = 'json' | 'clash' | 'v2ray' | 'plain' | 'surge' | 'quantumult' | 'loon'

const FORMAT_OPTIONS: { value: FormatKey; labelKey: string }[] = [
  { value: 'json', labelKey: 'distribute.formatJson' },
  { value: 'clash', labelKey: 'distribute.formatClash' },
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
  json: 'json',
  clash: 'yaml',
  v2ray: 'txt',
  plain: 'txt',
  surge: 'conf',
  quantumult: 'conf',
  loon: 'conf',
}

export default function DistributePage() {
  const { t } = useI18n()

  // Form state. "any" sentinel values are omitted from the query so the
  // request stays clean and the backend applies no filter for that field.
  const [count, setCount] = useState<string>('5')
  const [strategy, setStrategy] = useState<string>('round-robin')
  const [country, setCountry] = useState<string>('any')
  const [tier, setTier] = useState<string>('any')
  const [anonymity, setAnonymity] = useState<string>('any')
  const [source, setSource] = useState<string>('any')
  const [format, setFormat] = useState<FormatKey>('json')

  // Fetch result (the in-browser inspected set) + selection. A fresh fetch
  // clears the selection since the node set changed.
  const [result, setResult] = useState<DistributeResult | null>(null)
  const [selectedNodes, setSelectedNodes] = useState<string[]>([])
  const [fetching, setFetching] = useState(false)
  const [refreshing, setRefreshing] = useState(false)

  // Stats + sources are auto-polled so the filter dropdowns and the overview
  // panel stay current as the pool changes.
  const statsFetch = useFetch<DistributeStats>(() => api.distribute.stats(), [], {
    pollMs: 30000,
  })
  const sourcesFetch = useFetch<Source[]>(() => api.sources.list(), [], {
    pollMs: 30000,
  })

  const stats = statsFetch.data
  const nodes_ = result?.nodes ?? []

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
      count: count && /^\d+$/.test(count) ? Number(count) : undefined,
      strategy: strategy && strategy !== 'round-robin' ? strategy : undefined,
      country: country !== 'any' ? country : undefined,
      tier: tier !== 'any' ? tier : undefined,
      anonymity: anonymity !== 'any' ? anonymity : undefined,
      source: source !== 'any' ? source : undefined,
    }),
    [count, strategy, country, tier, anonymity, source],
  )

  // Build a /api/distribute download URL for the given format, applying the
  // current form filters. The session token is appended via ?token= so the
  // download authenticates even if the SameSite=Strict session cookie is not
  // sent on a top-level navigation; same-origin nav also carries the cookie,
  // so this is belt-and-suspenders.
  const buildDownloadUrl = useCallback(
    (fmt: FormatKey) => {
      const params = new URLSearchParams()
      params.set('format', fmt)
      if (count && /^\d+$/.test(count)) params.set('count', count)
      if (strategy && strategy !== 'round-robin') params.set('strategy', strategy)
      if (country !== 'any') params.set('country', country)
      if (tier !== 'any') params.set('tier', tier)
      if (anonymity !== 'any') params.set('anonymity', anonymity)
      if (source !== 'any') params.set('source', source)
      const tok = getSession()?.token
      if (tok) params.set('token', tok)
      return `/api/distribute?${params.toString()}`
    },
    [count, strategy, country, tier, anonymity, source],
  )

  const handleFetch = useCallback(async () => {
    setFetching(true)
    try {
      const res = await api.distribute.get(buildParams())
      setResult(res)
      setSelectedNodes([])
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('distribute.fetchFailed')
      toast.error(t('distribute.fetchFailed'), { description: msg })
    } finally {
      setFetching(false)
    }
  }, [buildParams, t])

  const handleDownload = useCallback(
    (fmt: FormatKey) => {
      const a = document.createElement('a')
      a.href = buildDownloadUrl(fmt)
      a.download = `astroxy-distributed.${FORMAT_EXT[fmt]}`
      a.rel = 'noopener'
      document.body.appendChild(a)
      a.click()
      document.body.removeChild(a)
    },
    [buildDownloadUrl],
  )

  const handleSelectNode = (id: string) => {
    setSelectedNodes((prev) =>
      prev.includes(id) ? prev.filter((n) => n !== id) : [...prev, id],
    )
  }

  const handleSelectAll = () => {
    if (selectedNodes.length === nodes_.length) {
      setSelectedNodes([])
    } else {
      setSelectedNodes(nodes_.map((n) => n.id))
    }
  }

  const handleRefreshSelected = useCallback(async () => {
    if (selectedNodes.length === 0) {
      toast.error(t('distribute.refreshError'))
      return
    }
    setRefreshing(true)
    try {
      const res = await api.distribute.refresh(selectedNodes)
      // Merge refreshed nodes back into the result set by id, preserving
      // order. Nodes that vanished from the store are dropped.
      const byId = new Map(res.nodes.map((n) => [n.id, n]))
      const merged = nodes_
        .map((n) => byId.get(n.id) ?? n)
        .filter((n) => byId.has(n.id) || !selectedNodes.includes(n.id))
      setResult((prev) => (prev ? { ...prev, nodes: merged } : prev))
      toast.success(t('distribute.refreshSelected'), {
        description: t('distribute.resultsDesc', {
          count: res.refreshed,
          total: res.nodes.length,
        }),
      })
      statsFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('distribute.refreshFailed')
      toast.error(t('distribute.refreshFailed'), { description: msg })
    } finally {
      setRefreshing(false)
    }
  }, [selectedNodes, nodes_, t, statsFetch])

  const allSelected = nodes_.length > 0 && selectedNodes.length === nodes_.length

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
          <CardContent className="p-5 space-y-4">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
              {/* Count */}
              <div className="space-y-1.5">
                <Label className="text-xs text-muted-foreground">
                  {t('distribute.count')}
                </Label>
                <Input
                  type="number"
                  min={1}
                  max={500}
                  value={count}
                  onChange={(e) => setCount(e.target.value)}
                  className="h-9"
                />
                <p className="text-[10px] text-muted-foreground">
                  {t('distribute.countHint')}
                </p>
              </div>

              {/* Strategy */}
              <div className="space-y-1.5">
                <Label className="text-xs text-muted-foreground">
                  {t('distribute.strategy')}
                </Label>
                <Select value={strategy} onValueChange={setStrategy}>
                  <SelectTrigger className="h-9 w-full">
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
                <Label className="text-xs text-muted-foreground">
                  {t('distribute.format')}
                </Label>
                <Select value={format} onValueChange={(v) => setFormat(v as FormatKey)}>
                  <SelectTrigger className="h-9 w-full">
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
              <div className="space-y-1.5">
                <Label className="text-xs text-muted-foreground">
                  {t('distribute.country')}
                </Label>
                <Select value={country} onValueChange={setCountry}>
                  <SelectTrigger className="h-9 w-full">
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
                <Label className="text-xs text-muted-foreground">
                  {t('distribute.tier')}
                </Label>
                <Select value={tier} onValueChange={setTier}>
                  <SelectTrigger className="h-9 w-full">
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
                <Label className="text-xs text-muted-foreground">
                  {t('distribute.anonymity')}
                </Label>
                <Select value={anonymity} onValueChange={setAnonymity}>
                  <SelectTrigger className="h-9 w-full">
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
                <Label className="text-xs text-muted-foreground">
                  {t('distribute.source')}
                </Label>
                <Select value={source} onValueChange={setSource}>
                  <SelectTrigger className="h-9 w-full">
                    <SelectValue placeholder={t('distribute.source')} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="any">{t('distribute.anySource')}</SelectItem>
                    {sourcesFetch.data?.map((s) => (
                      <SelectItem key={s.id} value={s.name}>
                        {s.name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            </div>

            {/* Action buttons */}
            <div className="flex flex-wrap items-center gap-2 pt-1">
              <Button
                className="gap-2"
                onClick={handleFetch}
                disabled={fetching}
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
                onClick={() => handleDownload(format)}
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

        {/* Selected nodes table */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center justify-between border-b border-border pb-4">
            <div className="flex items-center gap-3">
              <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-primary/10">
                <Share2 className="h-5 w-5 text-primary" />
              </div>
              <div>
                <CardTitle className="text-sm font-semibold text-foreground">
                  {t('distribute.resultsTitle')}
                </CardTitle>
                <p className="text-xs text-muted-foreground">
                  {result
                    ? result.nodes.length === 1
                      ? t('distribute.resultsDescOne', {
                          total: result.total,
                        })
                      : t('distribute.resultsDesc', {
                          count: result.nodes.length,
                          total: result.total,
                        })
                    : t('distribute.statsDesc')}
                </p>
              </div>
            </div>
            <CardAction>
              <Button
                variant="outline"
                size="sm"
                className="h-8 gap-2"
                onClick={handleRefreshSelected}
                disabled={refreshing || selectedNodes.length === 0}
              >
                {refreshing ? (
                  <Loader2 className="h-4 w-4 animate-spin" />
                ) : (
                  <RefreshCw className="h-4 w-4" />
                )}
                {refreshing ? t('distribute.refreshing') : t('distribute.refreshSelected')}
              </Button>
            </CardAction>
          </CardHeader>
          <CardContent className="p-0">
            {fetching && !result ? (
              <div className="p-5">
                <Skeleton className="h-24 w-full" />
              </div>
            ) : nodes_.length === 0 ? (
              <div className="flex flex-col items-center justify-center px-5 py-10 text-center">
                <Share2 className="h-8 w-8 text-muted-foreground" />
                <p className="mt-3 text-sm font-medium text-foreground">
                  {t('distribute.noResults')}
                </p>
              </div>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-[40px] pl-5">
                      <Checkbox
                        checked={allSelected}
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
      </div>
    </AppShell>
  )
}
