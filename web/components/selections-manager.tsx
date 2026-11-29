'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { ValidatedForm } from '@/components/ui/validated-form'
import { useRef, useState } from 'react'
import Link from 'next/link'
import { api, ApiError } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useAuth } from '@/lib/auth-context'
import { useI18n } from '@/lib/i18n'
import { SelectionRecord, SelectionSpec } from '@/lib/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { ProbeViewSelect } from '@/components/probe-view-select'
import { useUnsavedChanges } from '@/lib/navigation-guard'

const parts = (value: string) => [...new Set(value.split(',').map(s => s.trim()).filter(Boolean))]
const fresh = (): SelectionRecord => ({ id: '', name: '', kind: 'view', owner: '', version: 0, spec: { version: 1 } })

export function SelectionsManager() {
  const { t } = useI18n()
  const { role, username } = useAuth()
  const records = useFetch(signal => api.selections.list(signal), [])
  const [draft, setDraft] = useState<SelectionRecord | null>(null)
  const [preview, setPreview] = useState<{ total: number; excluded: number } | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  useUnsavedChanges(!!draft)
  const sequence = useRef(0)
  const change = (spec: Partial<SelectionSpec>) => { sequence.current++; setPreview(null); setDraft(d => d && ({ ...d, spec: { ...d.spec, ...spec } })) }
  const open = (record: SelectionRecord) => { sequence.current++; setError(''); setPreview(null); setDraft(structuredClone(record)) }
  const save = async () => {
    if (!draft || busy) return
    setBusy(true); setError('')
    try { await api.selections.save(draft); setDraft(null); await records.refresh() }
    catch (err) { setError(err instanceof ApiError && err.status === 409 ? t('selections.conflict') : err instanceof Error ? err.message : t('selections.failed')) }
    finally { setBusy(false) }
  }
  return <section className="space-y-4 rounded-2xl border border-border bg-card p-5">
    <div className="flex flex-wrap items-center justify-between gap-3"><div><h2 className="text-lg font-semibold">{t('selections.title')}</h2><p className="mt-1 text-sm text-muted-foreground">{t('selections.hint')}</p></div><Button onClick={() => open(fresh())} disabled={busy || !!draft}>{t('selections.create')}</Button></div>
    {records.loading && <p role="status">{t('common.loading')}</p>}
    {records.error && <p role="alert" className="text-sm text-destructive">{records.error} <Button variant="outline" onClick={records.refresh}>{t('common.retry')}</Button></p>}
    {!records.loading && !records.error && records.data?.items.length === 0 && <p className="text-sm text-muted-foreground">{t('selections.empty')}</p>}
    <ul className="divide-y divide-border">{records.data?.items.map(rec => <li key={rec.id} className="flex flex-wrap items-center justify-between gap-3 py-3">
      <div><Link href={`/nodes?selection_id=${encodeURIComponent(rec.id)}`} className="text-sm font-medium text-primary underline-offset-4 hover:underline">{rec.name}</Link><p className="text-xs text-muted-foreground">{t(rec.kind === 'group' ? 'selections.group' : 'selections.view')} · v{rec.version}{records.data?.references?.[rec.id]?.length ? ` · ${t('selections.references')}: ${records.data?.references?.[rec.id]?.join(', ')}` : ''}</p></div>
      {(rec.kind === 'group' ? role === 'admin' : rec.owner === username) && <Button variant="outline" size="sm" disabled={busy || !!draft} onClick={() => open(rec)}>{t('common.edit')}</Button>}
    </li>)}</ul>
    {draft && <ValidatedForm className="space-y-4 border-t border-border pt-5" onSubmit={e => { e.preventDefault(); void save() }}>
      <fieldset disabled={busy} className="space-y-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <label className="grid gap-1.5 text-sm">{t('selections.name')}<Input required maxLength={80} value={draft.name} onChange={e => setDraft({ ...draft, name: e.target.value })} /></label>
          <label className="grid gap-1.5 text-sm">{t('selections.kind')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" disabled={!!draft.id} value={draft.kind} onValueChange={value => { const kind = value as 'group' | 'view'; setDraft({ ...draft, kind, spec: { ...draft.spec, statuses: kind === 'group' ? ['healthy'] : [] } }); setPreview(null); sequence.current++ }}><ChoiceOption value="view">{t('selections.view')}</ChoiceOption>{role === 'admin' && <ChoiceOption value="group">{t('selections.group')}</ChoiceOption>}</ChoiceSelect></label>
          {(['countries', 'protocols', 'qualityTypes', 'tags', 'scenarios', 'sourceIds', 'regions'] as const).map(field => <label key={field} className="grid gap-1.5 text-sm">{t(`selections.${field}`)}<Input key={`${draft.id}:${field}`} defaultValue={draft.spec[field]?.join(', ') ?? ''} onBlur={e => change({ [field]: parts(field === 'countries' ? e.target.value.toUpperCase() : e.target.value) })} /></label>)}
          <label className="grid gap-1.5 text-sm">{t('selections.minQuality')}<Input type="number" min={0} max={100} value={draft.spec.minQuality ?? 0} onChange={e => change({ minQuality: Number(e.target.value) })} /></label>
          <label className="grid gap-1.5 text-sm">{t('selections.maxLatency')}<Input type="number" min={0} max={3600000} value={draft.spec.maxLatency ?? 0} onChange={e => change({ maxLatency: Number(e.target.value) })} /></label>
          <label className="grid gap-1.5 text-sm">{t('selections.search')}<Input value={draft.spec.search ?? ''} onChange={e => change({ search: e.target.value })} /></label>
          <label className="grid gap-1.5 text-sm">{t('selections.status')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" value={draft.spec.statuses?.[0] ?? ''} disabled={draft.kind === 'group'} onValueChange={value => change({ statuses: value ? [value] : [] })}><ChoiceOption value="">{t('common.all')}</ChoiceOption>{['healthy', 'pending', 'unavailable', 'blacklisted', 'disabled'].map(status => <ChoiceOption key={status} value={status}>{t(`status.${status}`)}</ChoiceOption>)}</ChoiceSelect></label>
        </div>
        <ProbeViewSelect value={draft.spec.probeView || 'local'} onChange={probeView => change({ probeView })} />
        <p className="text-xs text-muted-foreground">{t('selections.logic')}</p>
      </fieldset>
      {preview && <p role="status" className="text-sm">{t('selections.previewResult', preview)}</p>}
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="outline" disabled={busy} onClick={async () => { const request = ++sequence.current; setError(''); try { const result = await api.selections.preview(draft.spec); if (request === sequence.current) setPreview(result) } catch (err) { if (request === sequence.current) setError(err instanceof Error ? err.message : t('selections.failed')) } }}>{t('selections.preview')}</Button>
        <Button type="submit" disabled={busy}>{t(busy ? 'assets.saving' : 'common.save')}</Button>
        <Button type="button" variant="ghost" disabled={busy} onClick={() => { sequence.current++; setDraft(null) }}>{t('common.cancel')}</Button>
        {draft.id && <Button type="button" variant="destructive" disabled={busy || !!records.data?.references?.[draft.id]?.length} onClick={async () => { setBusy(true); setError(''); try { await api.selections.remove(draft.id, draft.version); setDraft(null); await records.refresh() } catch (err) { setError(err instanceof Error ? err.message : t('selections.failed')) } finally { setBusy(false) } }}>{t('common.delete')}</Button>}
      </div>
    </ValidatedForm>}
  </section>
}
