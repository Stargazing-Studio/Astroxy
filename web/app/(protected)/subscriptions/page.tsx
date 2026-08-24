'use client'

import { useMemo, useState } from 'react'
import { AppShell } from '@/components/app-shell'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Badge } from '@/components/ui/badge'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Label } from '@/components/ui/label'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { useFetch } from '@/hooks/use-fetch'
import { api } from '@/lib/api'
import { SubMeta } from '@/lib/types'
import { toast } from 'sonner'
import {
  Copy,
  Download,
  RefreshCw,
  Rss,
  FileCode,
  Binary,
  CheckCircle,
  Loader2,
  ExternalLink,
  Layers,
  Gauge,
  Shuffle,
  Smartphone,
  Apple,
} from 'lucide-react'
import { useI18n } from '@/lib/i18n'

// All six subscription formats the backend renders. clash/v2ray/plain are the
// classic cross-platform formats; surge/quantumult/loon are the iOS/macOS-native
// formats (docs/API_CONTRACT.md §9).
type FormatKey = 'clash' | 'v2ray' | 'plain' | 'surge' | 'quantumult' | 'loon'

export default function SubscriptionsPage() {
  const [copied, setCopied] = useState<string | null>(null)
  const { t } = useI18n()

  const meta = useFetch<SubMeta>(() => api.sub.meta(), [])

  // URL builder state. Empty/any values omit the param so the URL stays clean.
  const [country, setCountry] = useState<string>('any')
  const [tier, setTier] = useState<string>('any')
  const [limit, setLimit] = useState<string>('')
  const [sort, setSort] = useState<string>('latency')
  const [token, setToken] = useState<string>('')

  // copy copies text to the clipboard. When a subToken is available from the
  // authenticated /api/sub/meta response (backend echoes it back to the logged-in
  // operator), the copy auto-appends ?token=<subToken> so the URL works without
  // the operator manually pasting a token into the builder. The operator can
  // still override the token via the builder input (which sets the explicit
  // `token` param).
  const copy = async (text: string, key: string) => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(key)
      toast.success(t('subscriptions.copied'))
      setTimeout(() => setCopied(null), 1500)
    } catch {
      toast.error(t('subscriptions.copyFailed'))
    }
  }

  const download = (url: string, filename: string) => {
    const a = document.createElement('a')
    a.href = url
    a.download = filename
    a.rel = 'noopener'
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
  }

  const clashUrl = meta.data?.clashUrl ?? '/api/sub?format=clash'
  const v2rayUrl = meta.data?.v2rayUrl ?? '/api/sub?format=v2ray'
  const plainUrl = meta.data?.plainUrl ?? '/api/sub?format=plain'
  const surgeUrl = meta.data?.surgeUrl ?? '/api/sub?format=surge'
  const quantumultUrl = meta.data?.quantumultUrl ?? '/api/sub?format=quantumult'
  const loonUrl = meta.data?.loonUrl ?? '/api/sub?format=loon'
  // subToken is echoed back by the authenticated /api/sub/meta endpoint so the
  // logged-in operator can build copy-ready URLs without hunting for the token.
  const subToken = meta.data?.subToken ?? ''

  // Derive a base URL (path + origin) from the clash URL so builder params are
  // appended to the real host even when meta hasn't loaded yet.
  const { origin: subOrigin, pathname: subPath } = useMemo(() => {
    try {
      const u = new URL(clashUrl, typeof window !== 'undefined' ? window.location.origin : 'http://localhost')
      return { origin: u.origin, pathname: u.pathname.replace(/\/api\/sub.*$/i, '/api/sub') }
    } catch {
      return { origin: '', pathname: '/api/sub' }
    }
  }, [clashUrl])

  // Build a query string from the URL builder state. "any"/empty values are
  // omitted so the default subscription URL (no params) still works. When the
  // operator has not entered an explicit token but a subToken is available from
  // meta, we inject it so every built URL is immediately usable without a
  // manual paste. The explicit token input still wins when present.
  const builderQuery = useMemo(() => {
    const params = new URLSearchParams()
    if (country && country !== 'any') params.set('country', country)
    if (tier && tier !== 'any') params.set('tier', tier)
    if (limit && /^\d+$/.test(limit)) params.set('limit', limit)
    if (sort && sort !== 'latency') params.set('sort', sort)
    if (token) params.set('token', token)
    else if (subToken) params.set('token', subToken)
    return params
  }, [country, tier, limit, sort, token, subToken])

  const buildUrl = (format: FormatKey) => {
    const q = new URLSearchParams(builderQuery)
    q.set('format', format)
    const qs = q.toString()
    const base = subOrigin ? `${subOrigin}${subPath}` : '/api/sub'
    return qs ? `${base}?${qs}` : `${base}?format=${format}`
  }

  const builtClash = buildUrl('clash')
  const builtV2ray = buildUrl('v2ray')
  const builtPlain = buildUrl('plain')
  const builtSurge = buildUrl('surge')
  const builtQuantumult = buildUrl('quantumult')
  const builtLoon = buildUrl('loon')

  // Country options from stats.byCountry (keys), sorted by count desc.
  const countryOptions = useMemo(() => {
    const m = meta.data?.stats?.byCountry
    if (!m) return [] as string[]
    return Object.entries(m)
      .sort((a, b) => b[1] - a[1])
      .map(([c]) => c)
  }, [meta.data])

  // Stats helpers.
  const stats = meta.data?.stats
  const topCountries = useMemo(() => {
    if (!stats?.byCountry) return [] as { name: string; count: number }[]
    return Object.entries(stats.byCountry)
      .sort((a, b) => b[1] - a[1])
      .slice(0, 5)
      .map(([name, count]) => ({ name, count }))
  }, [stats])
  const tierEntries = useMemo(() => {
    if (!stats?.byTier) return [] as { name: string; count: number }[]
    const order = ['ultrafast', 'fast', 'medium', 'slow', 'auto']
    return order
      .filter((k) => stats.byTier[k] != null)
      .map((name) => ({ name, count: stats.byTier[name] }))
  }, [stats])
  const schemeEntries = useMemo(() => {
    if (!stats?.byScheme) return [] as { name: string; count: number }[]
    return Object.entries(stats.byScheme)
      .sort((a, b) => b[1] - a[1])
      .map(([name, count]) => ({ name, count }))
  }, [stats])
  const maxScheme = schemeEntries.length ? Math.max(...schemeEntries.map((s) => s.count)) : 0

  const renderUrlRow = (
    key: FormatKey,
    url: string,
    filename: string,
  ) => (
    <div className="flex items-center gap-2">
      <Input
        readOnly
        value={url}
        className="font-mono text-xs"
        onFocus={(e) => e.target.select()}
      />
      <Button
        variant="outline"
        size="sm"
        className="gap-2"
        onClick={() => copy(url, key)}
      >
        {copied === key ? (
          <CheckCircle className="h-4 w-4 text-status-healthy" />
        ) : (
          <Copy className="h-4 w-4" />
        )}
        {t('common.copy')}
      </Button>
      <Button
        variant="outline"
        size="sm"
        className="gap-2"
        onClick={() => download(url, filename)}
      >
        <Download className="h-4 w-4" />
        {t('common.download')}
      </Button>
    </div>
  )

  return (
    <AppShell title={t('nav.subscriptions')} subtitle={t('subscriptions.subtitle')}>
      <div className="space-y-6 animate-fade-in">
        {/* Clash subscription */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center justify-between border-b border-border pb-4">
            <div className="flex items-center gap-3">
              <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-primary/10">
                <FileCode className="h-5 w-5 text-primary" />
              </div>
              <div>
                <CardTitle className="text-sm font-semibold text-foreground">
                  {t('subscriptions.clashTitle')}
                </CardTitle>
                <p className="text-xs text-muted-foreground">
                  {t('subscriptions.clashDesc')}
                </p>
              </div>
            </div>
            <Button
              variant="ghost"
              size="sm"
              className="h-8 gap-2"
              onClick={() => meta.refresh()}
              disabled={meta.loading}
            >
              {meta.loading ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <RefreshCw className="h-4 w-4" />
              )}
              {t('common.refresh')}
            </Button>
          </CardHeader>
          <CardContent className="p-5 space-y-4">
            {meta.loading && !meta.data ? (
              <Skeleton className="h-10 w-full" />
            ) : meta.error ? (
              <p className="text-sm text-destructive">
                {t('subscriptions.loadFailed')}: {meta.error}
              </p>
            ) : (
              renderUrlRow('clash', builtClash, 'astroxy-clash.yaml')
            )}
          </CardContent>
        </Card>

        {/* V2ray subscription */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center gap-3 border-b border-border pb-4">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-chart-3/10">
              <Binary className="h-5 w-5 text-chart-3" />
            </div>
            <div>
              <CardTitle className="text-sm font-semibold text-foreground">
                {t('subscriptions.v2rayTitle')}
              </CardTitle>
              <p className="text-xs text-muted-foreground">
                {t('subscriptions.v2rayDesc')}
              </p>
            </div>
          </CardHeader>
          <CardContent className="p-5">
            {meta.loading && !meta.data ? (
              <Skeleton className="h-10 w-full" />
            ) : (
              renderUrlRow('v2ray', builtV2ray, 'astroxy-v2ray.txt')
            )}
          </CardContent>
        </Card>

        {/* Surge subscription (iOS/macOS) */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center gap-3 border-b border-border pb-4">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-chart-4/10">
              <Apple className="h-5 w-5 text-chart-4" />
            </div>
            <div>
              <CardTitle className="text-sm font-semibold text-foreground">
                {t('subscriptions.surgeTitle')}
              </CardTitle>
              <p className="text-xs text-muted-foreground">
                {t('subscriptions.surgeDesc')}
              </p>
            </div>
          </CardHeader>
          <CardContent className="p-5">
            {meta.loading && !meta.data ? (
              <Skeleton className="h-10 w-full" />
            ) : (
              renderUrlRow('surge', builtSurge, 'astroxy-surge.conf')
            )}
          </CardContent>
        </Card>

        {/* QuantumultX subscription (iOS/macOS) */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center gap-3 border-b border-border pb-4">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-chart-5/10">
              <Smartphone className="h-5 w-5 text-chart-5" />
            </div>
            <div>
              <CardTitle className="text-sm font-semibold text-foreground">
                {t('subscriptions.quantumultTitle')}
              </CardTitle>
              <p className="text-xs text-muted-foreground">
                {t('subscriptions.quantumultDesc')}
              </p>
            </div>
          </CardHeader>
          <CardContent className="p-5">
            {meta.loading && !meta.data ? (
              <Skeleton className="h-10 w-full" />
            ) : (
              renderUrlRow('quantumult', builtQuantumult, 'astroxy-quantumult.conf')
            )}
          </CardContent>
        </Card>

        {/* Loon subscription (iOS/macOS) */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center gap-3 border-b border-border pb-4">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-primary/10">
              <Smartphone className="h-5 w-5 text-primary" />
            </div>
            <div>
              <CardTitle className="text-sm font-semibold text-foreground">
                {t('subscriptions.loonTitle')}
              </CardTitle>
              <p className="text-xs text-muted-foreground">
                {t('subscriptions.loonDesc')}
              </p>
            </div>
          </CardHeader>
          <CardContent className="p-5">
            {meta.loading && !meta.data ? (
              <Skeleton className="h-10 w-full" />
            ) : (
              renderUrlRow('loon', builtLoon, 'astroxy-loon.conf')
            )}
          </CardContent>
        </Card>

        {/* Plain subscription */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center gap-3 border-b border-border pb-4">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-chart-2/10">
              <Rss className="h-5 w-5 text-chart-2" />
            </div>
            <div>
              <CardTitle className="text-sm font-semibold text-foreground">
                {t('subscriptions.plainTitle')}
              </CardTitle>
              <p className="text-xs text-muted-foreground">
                {t('subscriptions.plainDesc')}
              </p>
            </div>
          </CardHeader>
          <CardContent className="p-5">
            {meta.loading && !meta.data ? (
              <Skeleton className="h-10 w-full" />
            ) : (
              renderUrlRow('plain', builtPlain, 'astroxy-plain.txt')
            )}
          </CardContent>
        </Card>

        {/* URL Builder */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center gap-3 border-b border-border pb-4">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-chart-4/10">
              <Shuffle className="h-5 w-5 text-chart-4" />
            </div>
            <div>
              <CardTitle className="text-sm font-semibold text-foreground">
                {t('subscriptions.urlBuilderTitle')}
              </CardTitle>
              <p className="text-xs text-muted-foreground">
                {t('subscriptions.urlBuilderDesc')}
              </p>
            </div>
          </CardHeader>
          <CardContent className="p-5 space-y-4">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
              <div className="space-y-1.5">
                <Label className="text-xs text-muted-foreground">
                  {t('subscriptions.country')}
                </Label>
                <Select value={country} onValueChange={setCountry}>
                  <SelectTrigger className="h-9 w-full">
                    <SelectValue placeholder={t('subscriptions.country')} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="any">{t('common.all')}</SelectItem>
                    {countryOptions.map((c) => (
                      <SelectItem key={c} value={c}>
                        {c}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <Label className="text-xs text-muted-foreground">
                  {t('subscriptions.tier')}
                </Label>
                <Select value={tier} onValueChange={setTier}>
                  <SelectTrigger className="h-9 w-full">
                    <SelectValue placeholder={t('subscriptions.tier')} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="any">{t('common.all')}</SelectItem>
                    <SelectItem value="ultrafast">{t('tier.ultrafast')}</SelectItem>
                    <SelectItem value="fast">{t('tier.fast')}</SelectItem>
                    <SelectItem value="medium">{t('tier.medium')}</SelectItem>
                    <SelectItem value="slow">{t('tier.slow')}</SelectItem>
                    <SelectItem value="auto">{t('tier.auto')}</SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <Label className="text-xs text-muted-foreground">
                  {t('subscriptions.limit')}
                </Label>
                <Input
                  type="number"
                  min={1}
                  placeholder="100"
                  value={limit}
                  onChange={(e) => setLimit(e.target.value)}
                  className="h-9"
                />
              </div>

              <div className="space-y-1.5">
                <Label className="text-xs text-muted-foreground">
                  {t('subscriptions.sort')}
                </Label>
                <Select value={sort} onValueChange={setSort}>
                  <SelectTrigger className="h-9 w-full">
                    <SelectValue placeholder={t('subscriptions.sort')} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="latency">{t('subscriptions.sortLatency')}</SelectItem>
                    <SelectItem value="quality">{t('subscriptions.sortQuality')}</SelectItem>
                    <SelectItem value="country">{t('subscriptions.sortCountry')}</SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5 sm:col-span-2 lg:col-span-2">
                <Label className="text-xs text-muted-foreground">
                  {t('subscriptions.token')}
                </Label>
                <Input
                  type="text"
                  autoComplete="off"
                  placeholder={t('subscriptions.tokenHint')}
                  value={token}
                  onChange={(e) => setToken(e.target.value)}
                  className="h-9 font-mono text-xs"
                />
              </div>
            </div>
            <p className="text-xs text-muted-foreground">
              {t('subscriptions.urlBuilderHint')}
            </p>
          </CardContent>
        </Card>

        {/* Subscription Overview (stats) */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center gap-3 border-b border-border pb-4">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-chart-5/10">
              <Gauge className="h-5 w-5 text-chart-5" />
            </div>
            <div>
              <CardTitle className="text-sm font-semibold text-foreground">
                {t('subscriptions.overviewTitle')}
              </CardTitle>
              <p className="text-xs text-muted-foreground">
                {t('subscriptions.overviewDesc')}
              </p>
            </div>
          </CardHeader>
          <CardContent className="p-5">
            {meta.loading && !meta.data ? (
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                {Array.from({ length: 4 }).map((_, i) => (
                  <Skeleton key={i} className="h-24 w-full" />
                ))}
              </div>
            ) : stats ? (
              <div className="space-y-6">
                {/* Total */}
                <div className="flex items-center gap-3">
                  <div className="flex h-12 w-12 items-center justify-center rounded-xl bg-primary/10">
                    <Layers className="h-6 w-6 text-primary" />
                  </div>
                  <div>
                    <p className="text-xs uppercase text-muted-foreground">
                      {t('subscriptions.totalNodes')}
                    </p>
                    <p className="text-2xl font-semibold text-foreground">
                      {stats.total}
                    </p>
                  </div>
                </div>

                <div className="grid grid-cols-1 gap-6 lg:grid-cols-3">
                  {/* By protocol */}
                  <div className="space-y-2">
                    <p className="text-xs font-medium text-muted-foreground">
                      {t('subscriptions.byProtocol')}
                    </p>
                    {schemeEntries.length ? (
                      <div className="space-y-1.5">
                        {schemeEntries.map((s) => (
                          <div key={s.name} className="flex items-center gap-2">
                            <span className="w-16 shrink-0 text-xs font-mono text-foreground">
                              {s.name}
                            </span>
                            <div className="h-2 flex-1 overflow-hidden rounded-full bg-muted">
                              <div
                                className="h-full rounded-full bg-primary"
                                style={{
                                  width: `${maxScheme ? Math.max(4, Math.round((s.count / maxScheme) * 100)) : 0}%`,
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
                      {t('subscriptions.byCountry')}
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
                      {t('subscriptions.byTier')}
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

        {/* Generated groups preview */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="border-b border-border pb-4">
            <CardTitle className="text-sm font-semibold text-foreground">
              {t('subscriptions.groupsTitle')}
            </CardTitle>
            <p className="text-xs text-muted-foreground">
              {t('subscriptions.groupsDesc')}
            </p>
          </CardHeader>
          <CardContent className="p-5">
            {meta.loading && !meta.data ? (
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
                {Array.from({ length: 8 }).map((_, i) => (
                  <Skeleton key={i} className="h-16 w-full" />
                ))}
              </div>
            ) : meta.data?.groups?.length ? (
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
                {meta.data.groups.map((g) => (
                  <div
                    key={g.name}
                    className="flex items-center justify-between rounded-xl border border-border bg-muted/30 p-3"
                  >
                    <div className="min-w-0">
                      <p className="truncate text-sm font-medium text-foreground">
                        {g.name}
                      </p>
                      <p className="text-[10px] uppercase text-muted-foreground">
                        {g.type || t('subscriptions.groupTypeDefault')}
                      </p>
                    </div>
                    <Badge variant="secondary" className="ml-2 shrink-0">
                      {g.count}
                    </Badge>
                  </div>
                ))}
              </div>
            ) : (
              <div className="flex flex-col items-center justify-center py-10 text-center">
                <ExternalLink className="h-8 w-8 text-muted-foreground" />
                <p className="mt-3 text-sm font-medium text-foreground">
                  {t('subscriptions.noGroupsTitle')}
                </p>
                <p className="mt-1 text-xs text-muted-foreground">
                  {t('subscriptions.noGroupsDesc')}
                </p>
              </div>
            )}
          </CardContent>
        </Card>
      </div>
    </AppShell>
  )
}
