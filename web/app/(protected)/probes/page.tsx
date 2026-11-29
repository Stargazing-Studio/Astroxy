'use client'

import { Hint } from '@/components/ui/hint'
import { ValidatedForm, validateForm } from '@/components/ui/validated-form'
import { Checkbox } from '@/components/ui/checkbox'
import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { useEffect, useRef, useState } from 'react'
import { AppShell } from '@/components/app-shell'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from '@/components/ui/dialog'
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogCancel,
  AlertDialogAction,
} from '@/components/ui/alert-dialog'
import { Progress } from '@/components/ui/progress'
import { useFetch } from '@/hooks/use-fetch'
import { useAuth } from '@/lib/auth-context'
import { useI18n } from '@/lib/i18n'
import { api } from '@/lib/api'
import type { ProbeAgent, ProbeResult, ProbeDeployment } from '@/lib/types'
import { probeDraft, probeSettings, type ProbeDraft } from '@/lib/probe-settings'
import { ProbeObservationDetails } from '@/components/probe-observation'
import { ScenarioResults } from '@/components/scenario-results'
import { ProbeSettingsFields } from '@/components/probe-settings-fields'
import { ProbeCoverage } from '@/components/probe-coverage'
import { ResourceState } from '@/components/resource-state'
import { requestNavigation, useUnsavedChanges } from '@/lib/navigation-guard'
import { cn } from '@/lib/utils'
import { Download, Globe2, Plus, RefreshCw, Settings2 } from 'lucide-react'

function download(text: string, name: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'text/plain;charset=utf-8' }))
  const link = document.createElement('a')
  link.href = url
  link.download = name
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
function ResultState({ result }: { result?: ProbeResult }) {
  const { t, locale } = useI18n()
  const state = result?.state ?? 'pending'
  const date =
    result?.checked_at && !result.checked_at.startsWith('0001')
      ? new Date(result.checked_at).toLocaleString(locale)
      : ''
  return (
    <Hint content={[date, result?.error, result?.skipped].filter(Boolean).join(' · ')}><span tabIndex={0}

      className={cn(
        'inline-flex whitespace-nowrap rounded-md px-2 py-1 text-sm',
        state === 'healthy'
          ? 'bg-status-healthy/10 text-status-healthy'
          : state === 'unavailable'
            ? 'bg-status-unavailable/10 text-status-unavailable'
            : 'bg-muted text-muted-foreground'
      )}
    >
      {t(`probes.states.${state}`)}
      {state === 'healthy' && result ? ` · ${result.latency_ms} ms` : ''}
    </span></Hint>
  )
}

function ProbeDetails({ selection, onClose }: { selection: ProbeResult | null; onClose: () => void }) {
  const { t, locale } = useI18n()
  const request = useFetch(
    (signal) => api.probes.results(selection!.agent_id, { node_id: selection!.node_id, size: 1 }, signal),
    [selection?.agent_id, selection?.node_id],
    { skipInitial: !selection }
  )
  const detail = request.data?.items[0]
  return (
      <Dialog open={!!selection} onOpenChange={(open) => { if (!open) onClose() }}>
        <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-xl">
          <DialogHeader><DialogTitle>{t('probes.measurementDetails')}</DialogTitle>
            <DialogDescription>{selection?.name || selection?.node_id}</DialogDescription></DialogHeader>
          <ResourceState label={t('probes.measurementDetails')} state={request} />
          {request.loading && <p role="status">{t('common.loading')}</p>}
          {!request.loading && !request.error && request.data?.items.length === 0 && <p role="status">{t('probes.resultGone')}</p>}
          {detail && <div className="space-y-4 text-sm">
            <ResultState result={detail} />
            {detail.stale_reason && <p>{t(`probes.staleReasons.${detail.stale_reason}`)}</p>}
            <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2">
              <dt>{t('probes.sourceIP')}</dt><dd className="break-all font-mono">{detail.source_ip || '—'}</dd>
              <dt>{t('probes.exitIP')}</dt><dd className="break-all font-mono">{detail.egress_ip || '—'}</dd>
              <dt>{t('probes.checkedAt')}</dt><dd>{detail.checked_at && !detail.checked_at.startsWith('0001') ? new Date(detail.checked_at).toLocaleString(locale) : '—'}</dd>
              <dt>{t('probes.expiresAt')}</dt><dd>{detail.expires_at && !detail.expires_at.startsWith('0001') ? new Date(detail.expires_at).toLocaleString(locale) : '—'}</dd>
            </dl>
            {(detail.error || detail.skipped) && <p className="break-words">{t('probes.reason')}: {detail.error || detail.skipped}</p>}
            {detail.observation && <ProbeObservationDetails observation={detail.observation} />}
          <ScenarioResults value={detail.scenarios} />
            {detail.parameters && <>
              <p>{t('probes.effectiveParameters', { timeout: detail.parameters.timeout_s || 5, concurrency: detail.parameters.concurrency || 8 })}</p>
              <div><p className="font-medium">{t('probes.targets')}</p><ul className="mt-2 space-y-1 break-all">{detail.parameters.targets?.map(url => <li key={url}>{url}</li>)}</ul></div>
              {detail.parameters.check_targets?.map(target => <div key={target.url} className="rounded-md border p-3"><p className="break-all font-mono text-sm">{target.url}</p><p>{t('checks.status')}: {target.status || '2xx'}</p>{target.bodyContains && <p className="whitespace-pre-wrap break-words">{t('checks.body')}: {target.bodyContains}</p>}</div>)}
              <div><p className="font-medium">{t('probes.echoURLs')}</p><ul className="mt-2 space-y-1 break-all">{detail.parameters.echo_urls?.map(url => <li key={url}>{url}</li>)}</ul></div>
            </>}
          </div>}
        </DialogContent>
      </Dialog>
  )
}

export default function ProbesPage() {
  const { t, locale } = useI18n()
  const { role } = useAuth()
  const rateFormat = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 })
  const canEdit = role === 'admin' || role === 'operator'
  const isAdmin = role === 'admin'
  const agents = useFetch((signal) => api.probes.list(signal), [], { pollMs: 5000 })
  const [view, setView] = useState<'matrix' | 'agent'>('matrix')
  const [selected, setSelected] = useState('')
  const [compareA, setCompareA] = useState('')
  const [compareB, setCompareB] = useState('')
  const [stateA, setStateA] = useState('healthy')
  const [stateB, setStateB] = useState('unavailable')
  const [comparable, setComparable] = useState(true)
  const [sourceIP, setSourceIP] = useState('')
  const [state, setState] = useState('')
  const [search, setSearch] = useState('')
  const [composing, setComposing] = useState(false)
  const [query, setQuery] = useState('')
  const [page, setPage] = useState(1)
  const completedQuery = useRef('')
  const [detail, setDetail] = useState<ProbeResult | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [editing, setEditing] = useState<ProbeDraft | null>(null)
  const [confirmation, setConfirmation] = useState<{
    agent: ProbeAgent
    action: 'remove' | 'rotate'
    draft: ProbeDraft
  } | null>(null)
  const [credential, setCredential] = useState<{ name: string; config: ProbeDeployment } | null>(null)
  const [downloadStarted, setDownloadStarted] = useState(false)
  const [credentialClose, setCredentialClose] = useState(false)
  const initialDraft = useRef('')
  const draftDirty = editing !== null && JSON.stringify(editing) !== initialDraft.current
  useUnsavedChanges(draftDirty || confirmation !== null || credential !== null)
  const openEditor = (draft: ProbeDraft) => { initialDraft.current = JSON.stringify(draft); setEditing(draft) }
  const closeEditor = () => { if (!busy) requestNavigation(() => setEditing(null)) }
  useEffect(() => { setDownloadStarted(false) }, [credential])
  const changeDraft = (patch: Partial<ProbeDraft>) => setEditing((draft) => draft ? { ...draft, ...patch } : draft)
  useEffect(() => {
    if (composing) return
    const timer = setTimeout(() => {
      setQuery(search)
      setPage(1)
    }, 300)
    return () => clearTimeout(timer)
  }, [search, composing])
  useEffect(() => {
    if (agents.data && !agents.data.some((a) => a.id === selected))
      setSelected(agents.data[0]?.id ?? '')
  }, [agents.data, selected])
  useEffect(() => {
    if (!agents.data) return
    const exists = (id: string) => agents.data!.some(a => a.id === id)
    if (compareA && !exists(compareA)) { setCompareA(''); setPage(1) }
    if (compareB && !exists(compareB)) { setCompareB(''); setPage(1) }
  }, [agents.data, compareA, compareB])
  const resultPollMs = agents.data?.some(a => a.enabled && a.status === 'online' && a.run?.state === 'running') ? 5000 : 30000
  const matrixQuery = {
    search: query, page, size: 25, summary: true,
    agent_a: compareA || undefined, state_a: compareA ? stateA : undefined,
    agent_b: compareB || undefined, state_b: compareB ? stateB : undefined,
    comparable: compareA && compareB ? comparable : undefined,
  }
  const queryKey = JSON.stringify([view, selected, sourceIP, state, matrixQuery])
  const matrix = useFetch(
    async (signal) => {
      const value = await api.probes.matrix(matrixQuery, signal)
      if (!signal?.aborted) completedQuery.current = queryKey
      return value
    },
    [query, page, compareA, compareB, stateA, stateB, comparable],
    { pollMs: view === 'matrix' ? resultPollMs : 0, skipInitial: view !== 'matrix' }
  )
  const results = useFetch(
    async (signal) => {
      const value = selected
        ? await api.probes.results(
            selected,
            { source_ip: sourceIP, state, search: query, page, size: 25, summary: true },
            signal
          )
        : { items: [], total: 0, coverage: undefined }
      if (!signal?.aborted) completedQuery.current = queryKey
      return value
    },
    [selected, sourceIP, state, query, page],
    { pollMs: view === 'agent' ? resultPollMs : 0, skipInitial: view !== 'agent' }
  )
  const active = agents.data?.find((a) => a.id === selected)
  const data = view === 'matrix' ? matrix : results
  const hasFilters = Boolean(search || (view === 'matrix' ? compareA || compareB : sourceIP || state))
  const clearFilters = () => {
    setSearch('')
    setQuery('')
    setCompareA('')
    setCompareB('')
    setSourceIP('')
    setState('')
    setPage(1)
  }
  useEffect(() => {
    if (completedQuery.current === queryKey && !data.loading && !data.error && data.data) setPage(current => Math.min(current, Math.max(1, Math.ceil(data.data!.total / 25))))
  }, [queryKey, data.data, data.loading, data.error])
  const refresh = async () => {
    await Promise.all([agents.refresh(), (view === 'matrix' ? matrix.refresh() : results.refresh())])
  }
  const act = async (fn: () => Promise<unknown>) => {
    if (busy) return
    setBusy(true)
    setError(null)
    try {
      await fn()
      await refresh()
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setBusy(false)
    }
  }
  const choose = (id: string) => {
    setSelected(id)
    setSourceIP('')
    setState('')
    setPage(1)
    setView('agent')
  }
  const startAll = () =>
    act(async () => {
      const eligible = (agents.data ?? []).filter((a) => a.enabled && a.run?.state !== 'running')
      const outcome = await Promise.allSettled(eligible.map((a) => api.probes.start(a.id)))
      const failed = outcome.flatMap((r, i) =>
        r.status === 'rejected'
          ? [
              `${eligible[i].name}: ${r.reason instanceof Error ? r.reason.message : String(r.reason)}`,
            ]
          : []
      )
      if (failed.length) {
        await refresh()
        throw new Error(failed.join('; '))
      }
    })
  const save = () =>
    act(async () => {
      if (!editing) return
      const settings = probeSettings(editing)
      if (![settings.interval_s, settings.timeout_s, settings.concurrency].every(Number.isSafeInteger)) throw new Error(t('probes.wholeNumbers'))
      if (editing.id) await api.probes.update({ ...settings, id: editing.id })
      else {
        const created = await api.probes.create(settings)
        setCredential({ name: created.agent.name, config: created.config })
        setSelected(created.agent.id)
      }
      setEditing(null)
    })
  return (
    <AppShell title={t('probes.title')} subtitle={t('probes.subtitle')}>
      <div className="space-y-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <p className="max-w-3xl text-sm text-muted-foreground">{t('probes.scope')}</p>
          <div className="flex gap-2">
            {canEdit && (
              <Button
                variant="outline"
                disabled={
                  busy || !agents.data?.some((a) => a.enabled && a.run?.state !== 'running')
                }
                onClick={startAll}
              >
                <RefreshCw className="mr-2 h-4 w-4" />
                {t('probes.checkAll')}
              </Button>
            )}
            {isAdmin && (
              <Button
                onClick={() => {
                  setError(null)
                  openEditor(probeDraft({}, window.location.origin))
                }}
              >
                <Plus className="mr-2 h-4 w-4" />
                {t('probes.add')}
              </Button>
            )}
          </div>
        </div>
        {error && !editing && !confirmation && (
          <div
            role="alert"
            className="rounded-lg border border-destructive/30 p-4 text-sm text-destructive"
          >
            {error}
            <Button variant="ghost" className="ml-3" onClick={() => setError(null)}>
              {t('common.close')}
            </Button>
          </div>
        )}
        <ResourceState label={t('probes.title')} state={agents} />
        {agents.loading && !agents.data ? (
          <p role="status">{t('common.loading')}</p>
        ) : agents.data?.length === 0 ? (
          <div className="rounded-xl border border-dashed p-8">
            <Globe2 className="mb-4 h-8 w-8 text-primary" />
            <h2 className="text-lg font-medium">{t('probes.empty')}</h2>
            <p className="mt-2 max-w-2xl text-sm text-muted-foreground">{t('probes.emptyHint')}</p>
          </div>
        ) : (
          <>
            <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
              {agents.data?.map((a) => (
                <section
                  key={a.id}
                  className={cn(
                    'rounded-2xl border bg-card p-4',
                    view === 'agent' && selected === a.id ? 'border-primary' : 'border-border'
                  )}
                >
                  <div className="flex items-start justify-between gap-3">
                    <button className="min-w-0 text-left" onClick={() => choose(a.id)}>
                      <span className="block truncate font-medium">{a.name}</span>
                      <span className="mt-1 block text-sm text-muted-foreground">
                        {a.region || t('probes.noRegion')} · {t(`probes.states.${a.status}`)}
                      </span>
                    </button>
                    {isAdmin && (
                      <Button
                        size="icon"
                        variant="ghost"
                        aria-label={t('probes.editName', { name: a.name })}
                        onClick={() => {
                          setError(null)
                          openEditor(probeDraft(a, window.location.origin))
                        }}
                      >
                        <Settings2 className="h-4 w-4" />
                      </Button>
                    )}
                  </div>
                  <p className="mt-3 break-all font-mono text-sm">
                    {a.source_ip || t('probes.awaitingIP')}
                  </p>
                    {a.cleanup_protection && <p className="mt-2 text-sm text-muted-foreground">
                      {t(`cleanupGrace.states.${a.cleanup_protection}`)}
                      {a.cleanup_grace_until && ` · ${new Date(a.cleanup_grace_until).toLocaleString()}`}
                    </p>}
                  {a.run && (
                    <div className="mt-3 text-sm">
                      <p>
                        {t(`probes.states.${a.run.state}`)} · {a.run.done}/{a.run.total}
                      </p>
                      {a.run.state === 'running' && (
                        <Progress
                          aria-label={a.name}
                          value={a.run.total ? (a.run.done / a.run.total) * 100 : 0}
                          className="mt-2 h-1.5"
                        />
                      )}
                      <p className="mt-2 text-muted-foreground">
                        {t('probes.counts', {
                          healthy: a.run.healthy,
                          unhealthy: a.run.unhealthy,
                          skipped: a.run.skipped,
                        })}
                      </p>
                      {a.run.pace && <p className="mt-2 text-muted-foreground">{t('probes.runPace', { rate: rateFormat.format(a.run.pace.processed_per_second), minutes: Math.ceil(a.run.pace.estimated_total_s / 60) })}</p>}
                      {a.run.pace?.coverage_limited && <p className="mt-2 text-status-pending">{t('probes.capacityWarning', { minutes: Math.ceil(a.run.pace.freshness_window_s / 60) })}</p>}
                    </div>
                  )}
                  <div className="mt-3 flex flex-wrap gap-2">
                    <Button size="sm" variant="outline" onClick={() => choose(a.id)}>
                      {t('probes.results')}
                    </Button>
                    {canEdit && (
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={busy || !a.enabled}
                        onClick={() =>
                          void act(() =>
                            a.run?.state === 'running'
                              ? api.probes.cancel(a.id)
                              : api.probes.start(a.id)
                          )
                        }
                      >
                        {t(a.run?.state === 'running' ? 'probes.cancel' : 'probes.check')}
                      </Button>
                    )}
                  </div>
                </section>
              ))}
            </div>
            <section className="rounded-2xl border border-border bg-card">
              <div className="flex flex-wrap items-center justify-between gap-3 border-b p-4">
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    variant={view === 'matrix' ? 'secondary' : 'ghost'}
                    onClick={() => {
                      setView('matrix')
                      setPage(1)
                    }}
                  >
                    {t('probes.compare')}
                  </Button>
                  <Button
                    variant={view === 'agent' ? 'secondary' : 'ghost'}
                    onClick={() => {
                      setView('agent')
                      setPage(1)
                    }}
                  >
                    {active?.name ?? t('probes.results')}
                  </Button>
                </div>
                <Input
                  aria-label={t('probes.search')}
                  placeholder={t('probes.search')}
                  value={search}
                  onCompositionStart={() => setComposing(true)}
                  onCompositionEnd={() => setComposing(false)}
                  onChange={(e) => setSearch(e.target.value)}
                  className="max-w-xs"
                />
                {view === 'agent' && (
                  <div className="flex flex-wrap items-center gap-2">
                    <Input
                      aria-label={t('probes.sourceIP')}
                      placeholder={t('probes.sourceIP')}
                      value={sourceIP}
                      onChange={(e) => {
                        setSourceIP(e.target.value)
                        setPage(1)
                      }}
                      className="w-48"
                    />
                    <ChoiceSelect
                      aria-label={t('probes.state')}
                      className="h-9 rounded-md border bg-background px-2 text-sm"
                      value={state}
                      onValueChange={value => {
                        setState(value)
                        setPage(1)
                      }}
                    >
                      <ChoiceOption value="">{t('probes.allStates')}</ChoiceOption>
                      {['healthy', 'unavailable', 'pending', 'stale', 'skipped'].map((s) => (
                        <ChoiceOption key={s} value={s}>
                          {t(`probes.states.${s}`)}
                        </ChoiceOption>
                      ))}
                    </ChoiceSelect>
                    <Button
                      variant="outline"
                      disabled={busy || !selected || Boolean(state && state !== 'healthy')}
                      onClick={() =>
                        void act(async () => {
                          const text = await api.probes.exportUsable(selected, sourceIP, { search: query, state })
                          if (!text.trim()) throw new Error(t('probes.noExport'))
                          download(text, 'usable-proxies.txt')
                        })
                      }
                    >
                      <Download className="mr-2 h-4 w-4" />
                      {t('probes.export')}
                    </Button>
                  </div>
                )}
              </div>
              {view === 'matrix' && <div className="flex flex-wrap items-end gap-3 border-b p-4">
                {([
                  ['A', compareA, stateA, setCompareA, setStateA, compareB],
                  ['B', compareB, stateB, setCompareB, setStateB, compareA],
                ] as const).map(([label, agentId, resultState, setAgent, setResultState, other]) => <div key={label} className="space-y-2">
                  <Label htmlFor={`compare-${label}`}>{t('probes.comparePoint', { label })}</Label>
                  <div className="flex flex-wrap gap-2">
                    <ChoiceSelect id={`compare-${label}`} value={agentId} className="h-9 max-w-56 rounded-md border bg-background px-2 text-sm"
                      onValueChange={value => { setAgent(value); setPage(1) }}>
                      <ChoiceOption value="">{t('probes.anyPoint')}</ChoiceOption>
                      {agents.data?.filter(a => a.id !== other).map(a => <ChoiceOption key={a.id} value={a.id}>{a.name}</ChoiceOption>)}
                    </ChoiceSelect>
                    <ChoiceSelect aria-label={t('probes.compareState', { label })} value={resultState} disabled={!agentId} className="h-9 rounded-md border bg-background px-2 text-sm disabled:opacity-50"
                      onValueChange={value => { setResultState(value); setPage(1) }}>
                      {['healthy', 'unavailable', 'pending', 'stale', 'skipped'].map(value => <ChoiceOption key={value} value={value}>{t(`probes.states.${value}`)}</ChoiceOption>)}
                    </ChoiceSelect>
                  </div>
                </div>)}
                <label className="flex items-center gap-2 text-sm"><Checkbox  checked={comparable} disabled={!compareA || !compareB}
                  onCheckedChange={checked => { setComparable((checked === true)); setPage(1) }} />{t('probes.comparable')}</label>
                <Button variant="outline" disabled={busy || !compareA || stateA !== 'healthy'} onClick={() => void act(async () => {
                  const text = await api.probes.exportMatrix(matrixQuery, compareA)
                  if (!text.trim()) throw new Error(t('probes.noExport'))
                  download(text, 'matching-proxies.txt')
                })}><Download className="mr-2 h-4 w-4" />{t('probes.exportMatching')}</Button>
                <p className="w-full text-sm text-muted-foreground">{t('probes.comparisonHint')}</p>
              </div>}
              {view === 'agent' && results.data?.coverage && <div className="border-b p-4"><ProbeCoverage coverage={results.data.coverage} /></div>}
              <ResourceState label={t('probes.results')} state={data} />
              <div className="overflow-x-auto">
                {data.loading && !data.data ? (
                  <p className="p-5" role="status">
                    {t('common.loading')}
                  </p>
                ) : (
                  <table className="w-full text-left text-sm">
                    <thead className="bg-muted/30 text-muted-foreground">
                      <tr>
                        <th className="min-w-48 px-4 py-3">{t('probes.proxy')}</th>
                        {view === 'matrix' ? (
                          matrix.data?.agents.map((a) => (
                            <th key={a.id} className="min-w-44 px-4 py-3">
                              <button
                                onClick={() => choose(a.id)}
                                className="text-left font-medium hover:text-primary"
                              >
                                {a.name}
                                <span className="mt-1 block text-xs font-normal">
                                  {a.region} · {a.source_ip || '—'}
                                </span>
                              </button>
                              {matrix.data?.coverage?.[a.id] && <div className="mt-2 font-normal"><ProbeCoverage coverage={matrix.data.coverage[a.id]} /></div>}
                            </th>
                          ))
                        ) : (
                          <>
                            <th className="px-4 py-3">{t('probes.state')}</th>
                            <th className="px-4 py-3">{t('probes.sourceIP')}</th>
                            <th className="px-4 py-3">{t('probes.exitIP')}</th>
                            <th className="min-w-44 px-4 py-3">{t('probes.checkedAt')}</th>
                            <th className="px-4 py-3">{t('probes.reason')}</th>
                          </>
                        )}
                      </tr>
                    </thead>
                    <tbody>
                      {view === 'matrix'
                        ? matrix.data?.items.map((row) => (
                            <tr key={row.node_id} className="border-t">
                              <td className="max-w-xs px-4 py-3">
                                <Hint content={row.name}><p tabIndex={0} className="truncate" >
                                  {row.name}
                                </p></Hint>
                                <span className="text-xs text-muted-foreground">
                                  {row.protocol.toUpperCase()}
                                </span>
                              </td>
                              {matrix.data?.agents.map((a) => (
                                <td key={a.id} className="px-4 py-3">
                                  <button type="button" disabled={!row.results[a.id]} onClick={() => setDetail(row.results[a.id])} className="rounded-md focus-visible:outline-2 focus-visible:outline-primary"><ResultState result={row.results[a.id]} /></button>
                                </td>
                              ))}
                            </tr>
                          ))
                        : results.data?.items.map((row) => (
                            <tr key={row.node_id} className="border-t">
                              <td className="max-w-xs px-4 py-3">
                                <Hint content={row.name}><p tabIndex={0} className="truncate" >
                                  {row.name}
                                </p></Hint>
                                <span className="text-xs text-muted-foreground">
                                  {row.protocol.toUpperCase()}
                                </span>
                              </td>
                              <td className="px-4 py-3">
                                <button type="button" onClick={() => setDetail(row)} className="rounded-md focus-visible:outline-2 focus-visible:outline-primary"><ResultState result={row} /></button>
                              </td>
                              <td className="px-4 py-3 font-mono">{row.source_ip || '—'}</td>
                              <td className="px-4 py-3 font-mono">{row.egress_ip || '—'}</td>
                              <td className="px-4 py-3">
                                {row.checked_at && !row.checked_at.startsWith('0001')
                                  ? new Date(row.checked_at).toLocaleString(locale)
                                  : '—'}
                              </td>
                              <td className="max-w-sm break-words px-4 py-3 text-muted-foreground">
                                {row.error || row.skipped || '—'}
                              </td>
                            </tr>
                          ))}
                    </tbody>
                  </table>
                )}
                {data.data?.total === 0 && !data.loading && !data.error && (
                  <div className="space-y-3 p-8 text-center text-sm text-muted-foreground">
                    <p>{t(hasFilters ? 'nodes.noMatchesDesc' : 'probes.noResults')}</p>
                    {hasFilters && <Button variant="outline" onClick={clearFilters}>{t('nodes.clearFilters')}</Button>}
                  </div>
                )}
              </div>
              <div className="flex items-center justify-between gap-3 border-t p-4 text-sm">
                <span>{t('probes.page', { page, total: data.data?.total ?? 0 })}</span>
                <div className="flex gap-2">
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={page <= 1}
                    onClick={() => setPage((p) => p - 1)}
                  >
                    {t('common.previous')}
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={page * 25 >= (data.data?.total ?? 0)}
                    onClick={() => setPage((p) => p + 1)}
                  >
                    {t('common.next')}
                  </Button>
                </div>
              </div>
            </section>
            <p className="text-sm text-muted-foreground">{t('probes.refreshCadence', { seconds: resultPollMs / 1000 })} {t('probes.freshness')}</p>
          </>
        )}
      </div>
      <ProbeDetails selection={detail} onClose={() => setDetail(null)} />
      <Dialog
        open={!!editing}
        onOpenChange={(open) => {
          if (!open) closeEditor()
        }}
      >
        <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>{t(editing?.id ? 'probes.edit' : 'probes.add')}</DialogTitle>
            <DialogDescription>{t('probes.formHint')}</DialogDescription>
          </DialogHeader>
          {error && (
            <p role="alert" className="text-sm text-destructive">
              {error}
            </p>
          )}
          <ValidatedForm
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault()
              void save()
            }}
          >
            <fieldset disabled={busy} className="space-y-4">
            <div>
              <Label htmlFor="probe-name">{t('probes.name')}</Label>
              <Input
                id="probe-name"
                required
                maxLength={80}
                value={editing?.name ?? ''}
                onChange={(e) => changeDraft({ name: e.target.value })}
              />
            </div>
            <div>
              <Label htmlFor="probe-region">{t('probes.region')}</Label>
              <Input
                id="probe-region"
                maxLength={80}
                placeholder={t('probes.regionExample')}
                value={editing?.region ?? ''}
                onChange={(e) => changeDraft({ region: e.target.value })}
              />
            </div>
            <div>
              <Label htmlFor="probe-ip">{t('probes.expectedIP')}</Label>
              <Input
                id="probe-ip"
                value={editing?.expected_ip ?? ''}
                onChange={(e) => changeDraft({ expected_ip: e.target.value.trim() })}
              />
            </div>
            <div>
              <Label htmlFor="probe-interval">{t('probes.interval')}</Label>
              <Input
                id="probe-interval"
                type="number"
                min={0}
                max={86400}
                step={1}
                required
                value={editing?.interval_s ?? 300}
                onChange={(e) => changeDraft({ interval_s: e.target.value })}
              />
            </div>
            {editing && <ProbeSettingsFields draft={editing} onChange={changeDraft} />}
            {editing?.id && (
              <label className="flex items-center gap-2 text-sm">
                <Checkbox

                  checked={editing.enabled}
                  onCheckedChange={checked => changeDraft({ enabled: (checked === true) })}
                />
                {t('probes.enabled')}
              </label>
            )}
            <DialogFooter>
              {editing?.id && (
                <>
                  <Button
                    type="button"
                    variant="destructive"
                    disabled={busy}
                    onClick={() => {
                      setConfirmation({ agent: { ...editing, ...probeSettings(editing) } as ProbeAgent, action: 'remove', draft: editing })
                      setEditing(null)
                    }}
                  >
                    {t('probes.remove')}
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    disabled={busy}
                    onClick={(e) => {
                      if (!validateForm(e.currentTarget.form)) return
                      setConfirmation({ agent: { ...editing, ...probeSettings(editing) } as ProbeAgent, action: 'rotate', draft: editing })
                      setEditing(null)
                    }}
                  >
                    {t('probes.rotate')}
                  </Button>
                </>
              )}
              <Button type="submit" disabled={busy || !editing?.name?.trim()}>
                {t('common.save')}
              </Button>
            </DialogFooter>
            </fieldset>
          </ValidatedForm>
        </DialogContent>
      </Dialog>
      <Dialog
        open={!!credential}
        onOpenChange={(open) => {
          if (!open) setCredentialClose(true)
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('probes.deploy')}</DialogTitle>
            <DialogDescription>{t('probes.deployHint')}</DialogDescription>
          </DialogHeader>
          <p className="break-words text-sm">{t('probes.name')}: {credential?.name}</p>
          <p className="break-all text-sm">{t('probes.controller')}: {credential?.config.controller}</p>
          <p className="text-sm text-muted-foreground">{t('probes.httpsHint')}</p>
          <code className="block overflow-x-auto rounded-lg bg-muted p-3 text-sm">
            astroxy probe -config probe.yaml
          </code>
          <Button
            onClick={() => {
              if (!credential) return
              download(
                JSON.stringify(credential.config, null, 2),
                'probe.yaml'
              )
              setDownloadStarted(true)
            }}
          >
            <Download className="mr-2 h-4 w-4" />
            {t('probes.downloadConfig')}
          </Button>
          {downloadStarted && <p role="status" className="text-sm text-muted-foreground">{t('probes.downloadStarted')}</p>}
          <Button variant="outline" onClick={() => setCredential(null)}>{t('probes.savedCredential')}</Button>
        </DialogContent>
      </Dialog>
      <AlertDialog open={credentialClose} onOpenChange={setCredentialClose}>
        <AlertDialogContent>
          <AlertDialogHeader><AlertDialogTitle>{t('probes.closeCredential')}</AlertDialogTitle><AlertDialogDescription>{t('probes.closeCredentialHint')}</AlertDialogDescription></AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('probes.keepCredential')}</AlertDialogCancel>
            <AlertDialogAction onClick={() => { setCredential(null); setCredentialClose(false) }}>{t('probes.savedCredential')}</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      <AlertDialog
        open={!!confirmation}
        onOpenChange={(open) => {
          if (!open && !busy) { setEditing(confirmation?.draft ?? null); setConfirmation(null) }
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(`probes.${confirmation?.action ?? 'remove'}`)}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(`probes.${confirmation?.action ?? 'remove'}Hint`, {
                name: confirmation?.agent.name ?? '',
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
          <AlertDialogFooter>
            <AlertDialogCancel disabled={busy}>{t('common.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              disabled={busy}
              onClick={(event) => {
                event.preventDefault()
                const action = confirmation
                void act(async () => {
                  if (!action) return
                  if (action.action === 'remove') await api.probes.remove(action.agent.id)
                  else {
                    await api.probes.update({ ...probeSettings(action.draft), id: action.agent.id })
                    const result = await api.probes.rotate(action.agent.id)
                    setCredential({ name: action.agent.name, config: result.config })
                  }
                  setConfirmation(null)
                })
              }}
            >
              {t('common.confirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </AppShell>
  )
}
