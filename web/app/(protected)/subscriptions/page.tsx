'use client'

import { requestNavigation } from '@/lib/navigation-guard'
import { EntrySubscription } from '@/components/entry-subscription'

import { useEffect, useMemo, useRef, useState } from 'react'
import { SubscriptionGrants } from '@/components/subscription-grants'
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
import { useAuth } from '@/lib/auth-context'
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
  AlertTriangle,
} from 'lucide-react'
import { useI18n } from '@/lib/i18n'
import { ScenarioSelect } from '@/components/scenario-select'
import { ProbeViewSelect } from '@/components/probe-view-select'
import { SelectionSelect } from '@/components/selection-select'
import { NameTemplateField } from '@/components/name-template-field'
import { ExitSelection } from '@/components/exit-selection'
import { PACBuilder } from '@/components/pac-builder'
import { ClientTemplates } from '@/components/client-templates'

type FormatKey = 'clash' | 'v2ray' | 'plain' | 'surge' | 'quantumult' | 'loon' | 'sing-box' | 'mihomo'

const formats = [
  { key: 'clash', icon: FileCode, filename: 'astroxy-clash.yaml' },
  { key: 'mihomo', icon: FileCode, filename: 'astroxy-mihomo.yaml' },
  { key: 'sing-box', icon: FileCode, filename: 'astroxy-sing-box.json' },
  { key: 'v2ray', icon: Binary, filename: 'astroxy-v2ray.txt' },
  { key: 'surge', icon: Apple, filename: 'astroxy-surge.conf' },
  { key: 'quantumult', icon: Smartphone, filename: 'astroxy-quantumult.conf' },
  { key: 'loon', icon: Smartphone, filename: 'astroxy-loon.conf' },
  { key: 'plain', icon: Rss, filename: 'astroxy-plain.txt' },
] as const

export default function SubscriptionsPage() {
  const [copied, setCopied] = useState<{ key: FormatKey; text: string } | null>(null)
  const [manualCopy, setManualCopy] = useState<{ key: FormatKey; text: string } | null>(null)
  const linkInputs = useRef<Partial<Record<FormatKey, HTMLInputElement | null>>>({})
  const [downloading, setDownloading] = useState<FormatKey | null>(null)
  const downloadController = useRef<AbortController | null>(null)
  const { t } = useI18n()
  const { role } = useAuth()

  const [selectionID, setSelectionID] = useState('')
  const [nameTemplate, setNameTemplate] = useState('')
  const [scenario, setScenario] = useState('')
  const [probeView, setProbeView] = useState('local')
  const [uniqueExit, setUniqueExit] = useState(false)
  const [unknownExit, setUnknownExit] = useState(false)
  const meta = useFetch<SubMeta>((signal) => api.sub.meta(signal, probeView === 'local' ? undefined : probeView), [probeView])

  useEffect(() => () => downloadController.current?.abort(), [])
  useEffect(() => {
    if (!copied) return
    const timer = setTimeout(() => setCopied(null), 1500)
    return () => clearTimeout(timer)
  }, [copied])

  const [country, setCountry] = useState<string>('any')
  const [tier, setTier] = useState<string>('any')
  const [limit, setLimit] = useState<string>('')
  const [sort, setSort] = useState<string>('latency')
  const [token, setToken] = useState<string>('')

  const copy = async (text: string, key: FormatKey) => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied({ key, text })
      setManualCopy(null)
      toast.success(t('subscriptions.copied'))
    } catch {
      setManualCopy({ key, text })
      linkInputs.current[key]?.focus()
      linkInputs.current[key]?.select()
    }
  }

  const clashUrl = meta.data?.clashUrl ?? '/api/sub?format=clash'
  const subToken = meta.data?.subToken ?? ''
  const hasToken = !!token || !!subToken
  const tokenMissing = !!meta.data && !meta.error && !hasToken
  const limitValid = limit === '' || (/^\d+$/.test(limit) && Number.isSafeInteger(Number(limit)) && Number(limit) > 0)
  const canUseLinks = !!meta.data && !meta.error && hasToken && limitValid

  const { origin: subOrigin, pathname: subPath } = useMemo(() => {
    try {
      const u = new URL(clashUrl, typeof window !== 'undefined' ? window.location.origin : 'http://localhost')
      return { origin: u.origin, pathname: u.pathname.replace(/\/api\/sub.*$/i, '/api/sub') }
    } catch {
      return { origin: '', pathname: '/api/sub' }
    }
  }, [clashUrl])

  const builderParams = {
    selection_id: selectionID || undefined,
    name_template: nameTemplate || undefined,
    unique_exit_ip: uniqueExit || undefined,
    unknown_exit_ip: uniqueExit && unknownExit ? 'include' as const : undefined,
    probe_view: probeView === 'local' ? undefined : probeView,
      scenario: scenario || undefined,
    country: country !== 'any' ? country : undefined,
    tier: tier !== 'any' ? tier : undefined,
    limit: limit && limitValid ? Number(limit) : undefined,
    sort: sort !== 'latency' ? sort : undefined,
    token: token || subToken,
  }

  const buildUrl = (format: FormatKey) => {
    const q = new URLSearchParams()
    for (const [key, value] of Object.entries(builderParams)) {
      if (value !== undefined && value !== '') q.set(key, String(value))
    }
    q.set('format', format)
    const base = subOrigin ? `${subOrigin}${subPath}` : '/api/sub'
    return `${base}?${q}`
  }

  const download = async (format: FormatKey, filename: string) => {
    if (!canUseLinks || downloadController.current) return
    const controller = new AbortController()
    downloadController.current = controller
    setDownloading(format)
    try {
      const text = await api.sub.download({ ...builderParams, format }, controller.signal)
      if (controller.signal.aborted) return
      const url = URL.createObjectURL(new Blob([text], { type: 'text/plain;charset=utf-8' }))
      const a = document.createElement('a')
      a.href = url
      a.download = filename
      document.body.appendChild(a)
      a.click()
      a.remove()
      URL.revokeObjectURL(url)
    } catch (err) {
      if (!controller.signal.aborted) {
        toast.error(t('subscriptions.downloadFailed'), { description: err instanceof Error ? err.message : undefined })
      }
    } finally {
      downloadController.current = null
      if (!controller.signal.aborted) setDownloading(null)
    }
  }

  const countryOptions = useMemo(() => {
    const m = meta.data?.stats?.byCountry
    if (!m) return [] as string[]
    return Object.entries(m)
      .sort((a, b) => b[1] - a[1])
      .map(([c]) => c)
  }, [meta.data])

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
    <div className="space-y-2">
    <div className="grid grid-cols-2 gap-2 sm:flex sm:items-center">
      <Input
        ref={element => { linkInputs.current[key] = element }}
        readOnly
        value={url}
        aria-label={t('subscriptions.linkLabel', { format: key })}
        className="col-span-2 min-w-0 font-mono text-xs sm:flex-1"
        onFocus={(e) => e.target.select()}
      />
      <Button
        variant="outline"
        size="sm"
        className="gap-2"
        onClick={() => copy(url, key)}
        disabled={!canUseLinks}
      >
        {copied?.key === key && copied.text === url ? (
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
        onClick={() => download(key, filename)}
        disabled={!canUseLinks || downloading !== null}
      >
        {downloading === key ? <Loader2 className="h-4 w-4 animate-spin" /> : <Download className="h-4 w-4" />}
        {t('common.download')}
      </Button>
    </div>
    {manualCopy?.key === key && manualCopy.text === url && <p role="status" className="text-sm">{t('subscriptions.manualCopy')}</p>}
    </div>
  )

  return (
    <AppShell title={t('nav.subscriptions')} subtitle={t('subscriptions.subtitle')}>
      <div className="space-y-6 animate-fade-in">
        {meta.error && (
          <div role="alert" className="rounded-xl border border-destructive/40 p-4 text-sm">
            <p>{t('subscriptions.loadFailed')}: {meta.error}</p>
            <Button variant="outline" size="sm" className="mt-3" onClick={() => meta.refresh()}>{t('common.retry')}</Button>
          </div>
        )}
        {tokenMissing && (
          <div className="flex items-start gap-3 rounded-2xl border border-status-pending/30 bg-status-pending/10 p-4 text-sm text-status-pending">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
            <div>
              <p className="font-medium">{t(role === 'admin' ? 'subscriptions.notConfiguredTitle' : 'subscriptions.tokenRequiredTitle')}</p>
              <p className="mt-0.5">{t(role === 'admin' ? 'subscriptions.notConfiguredDesc' : 'subscriptions.tokenRequiredDesc')}</p>
            </div>
          </div>
        )}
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
            <ProbeViewSelect value={probeView} onChange={setProbeView} />
            <ScenarioSelect value={scenario} options={meta.data?.scenarios} onChange={setScenario} />
            <SelectionSelect value={selectionID} onChange={setSelectionID} groupsOnly />
            <NameTemplateField value={nameTemplate} onChange={setNameTemplate} />
            <ExitSelection unique={uniqueExit} unknown={unknownExit} onUnique={setUniqueExit} onUnknown={setUnknownExit} />
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
              <div className="space-y-1.5">
                <Label htmlFor="sub-country" className="text-xs text-muted-foreground">
                  {t('subscriptions.country')}
                </Label>
                <Select value={country} onValueChange={setCountry}>
                  <SelectTrigger id="sub-country" className="h-9 w-full">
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
                <Label htmlFor="sub-tier" className="text-xs text-muted-foreground">
                  {t('subscriptions.tier')}
                </Label>
                <Select value={tier} onValueChange={setTier}>
                  <SelectTrigger id="sub-tier" className="h-9 w-full">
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
                <Label htmlFor="sub-limit" className="text-xs text-muted-foreground">
                  {t('subscriptions.limit')}
                </Label>
                <Input
                  id="sub-limit"
                  type="number"
                  min={1}
                  step={1}
                  aria-invalid={!limitValid}
                  aria-describedby={!limitValid ? 'sub-limit-error' : undefined}
                  placeholder="100"
                  value={limit}
                  onChange={(e) => setLimit(e.target.value)}
                  className="h-9"
                />
                {!limitValid && <p id="sub-limit-error" role="alert" className="text-sm text-destructive">{t('subscriptions.limitInvalid')}</p>}
              </div>

              <div className="space-y-1.5">
                <Label htmlFor="sub-sort" className="text-xs text-muted-foreground">
                  {t('subscriptions.sort')}
                </Label>
                <Select value={sort} onValueChange={setSort}>
                  <SelectTrigger id="sub-sort" className="h-9 w-full">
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
                <Label htmlFor="sub-token" className="text-xs text-muted-foreground">
                  {t('subscriptions.token')}
                </Label>
                <Input
                  id="sub-token"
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

        {formats.map(({ key, icon: Icon, filename }) => (
          <Card key={key} className="rounded-2xl border-border bg-card">
            <CardHeader className="flex flex-wrap items-center justify-between gap-3 border-b border-border pb-4">
              <div className="flex w-full min-w-0 items-center gap-3 sm:w-auto sm:flex-1">
                <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-primary/10">
                  <Icon className="h-5 w-5 text-primary" />
                </div>
                <div className="min-w-0">
                  <CardTitle className="text-sm font-semibold text-foreground">{t(`subscriptions.${key}Title`)}</CardTitle>
                  <p className="text-sm text-muted-foreground">{t(`subscriptions.${key}Desc`)}</p>
                </div>
              </div>
              {key === 'clash' && (
                <Button variant="ghost" size="sm" className="ml-auto h-8 gap-2" onClick={() => meta.refresh()} disabled={meta.loading}>
                  {meta.loading ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
                  {t('common.refresh')}
                </Button>
              )}
            </CardHeader>
            <CardContent className="p-5">
              {meta.loading && !meta.data ? <Skeleton className="h-10 w-full" /> : (
                renderUrlRow(key, canUseLinks ? buildUrl(key) : '', filename)
              )}
            </CardContent>
          </Card>
        ))}

      <PACBuilder token={token || subToken} base={subOrigin ? `${subOrigin}${subPath}` : '/api/sub'} />
      {role === 'admin' && <SubscriptionAdministration />}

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
      <EntrySubscription />
    </AppShell>
  )
}

function SubscriptionAdministration() {
  const { t } = useI18n()
  const [active,setActive]=useState<'grants'|'templates'|null>(null)
  return <section className="rounded-2xl border border-border bg-card p-5">
    <h2 className="text-sm font-semibold">{t('workspace.subscriptionAdmin')}</h2>
    <div className="mt-3 flex flex-wrap gap-2">
      <Button variant={active==='grants'?'default':'outline'} aria-expanded={active==='grants'} onClick={()=>requestNavigation(()=>setActive(active==='grants'?null:'grants'))}>{t('grants.title')}</Button>
      <Button variant={active==='templates'?'default':'outline'} aria-expanded={active==='templates'} onClick={()=>requestNavigation(()=>setActive(active==='templates'?null:'templates'))}>{t('clientTemplates.title')}</Button>
    </div>
    {active && <div className="mt-5">{active==='grants'?<SubscriptionGrants />:<ClientTemplates />}</div>}
  </section>
}
