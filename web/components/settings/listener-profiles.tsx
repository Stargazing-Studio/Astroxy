'use client'

import { Checkbox } from '@/components/ui/checkbox'
import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { Disclosure, DisclosureTitle } from '@/components/ui/disclosure'
import { ValidatedForm } from '@/components/ui/validated-form'
import { useEffect, useId, useRef, useState } from 'react'
import { api } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import type { ListenerProfile, RuleConfig, SystemHealth } from '@/lib/types'
import { SelectionSelect } from '@/components/selection-select'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

type Draft = Omit<ListenerProfile, 'countries' | 'tags' | 'portStart' | 'portEnd' | 'minQuality' | 'stickyTTLSeconds' | 'maxDynamicSessions'> & {
  rowId: number; countries: string; tags: string; portStart: string; portEnd: string; minQuality: string; stickyTTLSeconds: string; maxDynamicSessions: string
}
const strategies = ['round-robin', 'random', 'least-latency', 'least-connections', 'weighted'] as const
const qualities = ['residential', 'datacenter', 'vpn', 'tor', 'proxy', 'unknown']
const parts = (text: string) => [...new Set(text.split(',').map(s => s.trim()).filter(Boolean))]

type Props = { initialProfiles: ListenerProfile[]; onDirtyChange: (dirty: boolean) => void; onBusyChange?: (busy: boolean) => void; onSaved: (profiles: ListenerProfile[], restart: boolean) => void; health: { data: SystemHealth | null; loading: boolean; error: string | null; refresh: () => Promise<boolean> } }

export function ListenerProfiles({ initialProfiles, onDirtyChange, onBusyChange, onSaved, health }: Props) {
  const { t } = useI18n()
  const id = useId()
  const sequence = useRef(0)
  const writing = useRef(false)
  const [draft, setDraft] = useState<Draft[]>([])
  const [dirty, setDirty] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  useEffect(() => {
    if (dirty) return
    setDraft(initialProfiles.map(p => ({ ...p, rowId: sequence.current++, countries: (p.countries ?? []).join(', '), tags: (p.tags ?? []).join(', '), portStart: String(p.portStart), portEnd: String(p.portEnd), minQuality: String(p.minQuality), stickyTTLSeconds: String(p.stickyTTLSeconds || 600), dynamicRouting: p.dynamicRouting ?? false, maxDynamicSessions: String(p.maxDynamicSessions || 1000) })))
  }, [initialProfiles, dirty])
  useEffect(() => { onDirtyChange(dirty); return () => onDirtyChange(false) }, [dirty, onDirtyChange])
  useEffect(() => { onBusyChange?.(busy); return () => onBusyChange?.(false) }, [busy, onBusyChange])
  const change = (next: Draft[]) => { setDraft(next); setDirty(true); setSaved(false); setError('') }
  const update = (index: number, patch: Partial<Draft>) => change(draft.map((p, i) => i === index ? { ...p, ...patch } : p))
  const add = () => change([...draft, { rowId: sequence.current++, name: '', bindAddress: '127.0.0.1', portStart: '10001', portEnd: '10001', countries: '', qualityTypes: [], minQuality: '0', tags: '', strategy: 'round-robin', apiKeys: [{ name: '', key: '' }], rules: [], stickyEnabled: false, stickyTTLSeconds: '600', dynamicRouting: false, maxDynamicSessions: '1000' }])
  const save = async () => {
    if (writing.current || !dirty) return
    const profiles: ListenerProfile[] = draft.map(({ rowId, ...p }) => ({ ...p, name: p.name.trim(), bindAddress: p.bindAddress.trim(), countries: parts(p.countries).map(s => s.toUpperCase()), tags: parts(p.tags), portStart: Number(p.portStart), portEnd: Number(p.portEnd), minQuality: Number(p.minQuality), stickyTTLSeconds: Number(p.stickyTTLSeconds), maxDynamicSessions: Number(p.maxDynamicSessions) }))
    writing.current = true; setBusy(true); setError(''); setSaved(false)
    try {
      const result = await api.config.save({ listenerProfiles: profiles })
      const fresh=await api.config.get();setDirty(false); setSaved(true); onSaved(fresh.listenerProfiles??profiles, !!result.requiresReload)
    } catch (err) { setError(err instanceof Error ? err.message : t('listeners.failed')) }
    finally { writing.current = false; setBusy(false) }
  }
  const label = (suffix: string, text: string, input: React.ReactElement) => <div className="min-w-0 space-y-1"><label htmlFor={`${id}-${suffix}`} className="text-sm font-medium">{text}</label>{input}</div>
  return <section id="settings-listeners" className="scroll-mt-36 space-y-4 rounded-2xl border bg-card p-5 sm:p-6">
    <div><h2 className="text-lg font-semibold">{t('listeners.title')}</h2><p className="mt-1 text-sm text-muted-foreground">{t('listeners.hint')}</p></div>
    <div className="space-y-2 rounded-lg bg-muted/50 p-3 text-sm">
      <div className="flex flex-wrap items-center justify-between gap-2"><strong>{t('listeners.running')}</strong><Button type="button" variant="ghost" size="sm" onClick={() => void health.refresh()} disabled={health.loading}>{t('common.refresh')}</Button></div>
      {health.error ? <p role="alert">{health.error}</p> : health.loading && !health.data ? <p>{t('common.loading')}</p> : (health.data?.listener?.profiles?.length ?? 0) === 0 ? <p className="text-muted-foreground">{t('listeners.noRunning')}</p> : <ul className="space-y-1">{health.data?.listener?.profiles?.map(p => <li key={p.name} className="break-words"><span className="font-medium">{p.name}</span> · {p.bind_address} · {p.ports.length ? p.ports.join(', ') : t('listeners.stopped')}</li>)}</ul>}
    </div>
    <ValidatedForm onSubmit={e => { e.preventDefault(); void save() }}>
      <fieldset disabled={busy} className="min-w-0 space-y-4">
        {draft.length === 0 && <p className="text-sm text-muted-foreground">{t('listeners.empty')}</p>}
        {draft.map((p, index) => <Disclosure key={p.rowId} open className="min-w-0 border-t py-4">
          <DisclosureTitle className="cursor-pointer break-words font-medium">{p.name || t('listeners.new')} · {p.portStart}–{p.portEnd}</DisclosureTitle>
          <div className="mt-4 space-y-4">
            <div className="grid gap-4 sm:grid-cols-2">
              {label(`${p.rowId}-name`, t('listeners.name'), <Input id={`${id}-${p.rowId}-name`} required maxLength={80} value={p.name} onChange={e => update(index, { name: e.target.value })} />)}
              {label(`${p.rowId}-bind`, t('listeners.bind'), <Input id={`${id}-${p.rowId}-bind`} value={p.bindAddress} placeholder="127.0.0.1" onChange={e => update(index, { bindAddress: e.target.value })} />)}
              {(['portStart', 'portEnd'] as const).map(field => <div key={field}>{label(`${p.rowId}-${field}`, t(`listeners.${field}`), <Input id={`${id}-${p.rowId}-${field}`} type="number" required min={1} max={65535} step={1} value={p[field]} onChange={e => update(index, { [field]: e.target.value })} />)}</div>)}
              {label(`${p.rowId}-countries`, t('listeners.countries'), <Input id={`${id}-${p.rowId}-countries`} value={p.countries} placeholder="US, JP" onChange={e => update(index, { countries: e.target.value })} />)}
              {label(`${p.rowId}-tags`, t('listeners.tags'), <Input id={`${id}-${p.rowId}-tags`} value={p.tags} onChange={e => update(index, { tags: e.target.value })} />)}
              <p className="text-sm text-muted-foreground">{t('scenarios.tagHint')}</p>
              {label(`${p.rowId}-quality`, t('listeners.minQuality'), <Input id={`${id}-${p.rowId}-quality`} type="number" required min={0} max={100} step={1} value={p.minQuality} onChange={e => update(index, { minQuality: e.target.value })} />)}
              {label(`${p.rowId}-strategy`, t('listeners.strategy'), <ChoiceSelect id={`${id}-${p.rowId}-strategy`} className="h-10 w-full rounded-md border bg-background px-3 text-sm" value={p.strategy || 'round-robin'} onValueChange={value => update(index, { strategy: value as ListenerProfile['strategy'] })}>{strategies.map(strategy => <ChoiceOption key={strategy} value={strategy}>{t(`listeners.strategies.${strategy}`)}</ChoiceOption>)}</ChoiceSelect>)}
            </div>
            <SelectionSelect value={p.smartGroupId ?? ''} onChange={smartGroupId => update(index, { smartGroupId })} groupsOnly disabled={busy} />
            <fieldset className="space-y-2"><legend className="text-sm font-medium">{t('listeners.qualityTypes')}</legend><div className="flex flex-wrap gap-x-5 gap-y-2">{qualities.map(q => <label key={q} className="flex items-center gap-2 text-sm"><Checkbox  checked={p.qualityTypes?.includes(q) ?? false} onCheckedChange={checked => update(index, { qualityTypes: (checked === true) ? [...(p.qualityTypes ?? []), q] : (p.qualityTypes ?? []).filter(item => item !== q) })} />{t(`listeners.quality.${q}`)}</label>)}</div></fieldset>
            <div className="flex flex-wrap items-end gap-4"><label className="flex items-center gap-2 text-sm"><Checkbox  checked={p.stickyEnabled} onCheckedChange={checked => update(index, { stickyEnabled: (checked === true) })} />{t('listeners.sticky')}</label>{p.stickyEnabled && label(`${p.rowId}-ttl`, t('listeners.ttl'), <Input id={`${id}-${p.rowId}-ttl`} type="number" min={1} max={86400} step={1} required value={p.stickyTTLSeconds} onChange={e => update(index, { stickyTTLSeconds: e.target.value })} />)}</div>
            <div className="space-y-3">
              <label className="flex items-center gap-2 text-sm"><Checkbox  checked={p.dynamicRouting} onCheckedChange={checked => update(index, { dynamicRouting: (checked === true) })} />{t('listeners.dynamic')}</label>
              {p.dynamicRouting && <><p className="text-sm text-muted-foreground">{t('listeners.dynamicHint')}</p>
                {label(`${p.rowId}-sessions`, t('listeners.maxSessions'), <Input id={`${id}-${p.rowId}-sessions`} type="number" min={1} max={10000} step={1} required value={p.maxDynamicSessions} onChange={e => update(index, { maxDynamicSessions: e.target.value })} />)}
                <div className="space-y-2 rounded-lg bg-muted/50 p-3 text-sm"><p>{t('listeners.usernameExample')}</p><code className="block break-all">astroxy;cc=US;type=residential;session=task01;ttl=600</code><p className="text-muted-foreground">{t('listeners.exampleHint')}</p></div>
              </>}
            </div>
            <fieldset className="space-y-3"><legend className="text-sm font-semibold">{t('listeners.keys')}</legend><p className="text-sm text-muted-foreground">{t('listeners.keysHint')}</p>
              {p.apiKeys.map((key, k) => <div key={k} className="grid gap-2 sm:grid-cols-[1fr_1fr_auto] sm:items-end">
                {label(`${p.rowId}-key-${k}-name`, t('listeners.keyName'), <Input id={`${id}-${p.rowId}-key-${k}-name`} disabled={!!key.id && !key.key} required value={key.name} maxLength={255} autoComplete="off" onChange={e => update(index, { apiKeys: p.apiKeys.map((item, i) => i === k ? { ...item, name: e.target.value } : item) })} />)}
                {label(`${p.rowId}-key-${k}-secret`, t('listeners.keySecret'), <Input id={`${id}-${p.rowId}-key-${k}-secret`} type="password" disabled={!!key.id && !key.key} placeholder={!key.key&&key.id?t('clients.hashedKey'):undefined} required={!key.id || !!key.key} maxLength={255} autoComplete="new-password" value={key.key} onChange={e => update(index, { apiKeys: p.apiKeys.map((item, i) => i === k ? { ...item, key: e.target.value } : item) })} />)}
                <Button type="button" variant="outline" disabled={p.apiKeys.length <= 1 || (!!key.id&&!key.key)} onClick={() => update(index, { apiKeys: p.apiKeys.filter((_, i) => i !== k) })}>{t('listeners.removeKey')}</Button>
              </div>)}<Button type="button" variant="outline" disabled={p.apiKeys.length >= 64} onClick={() => update(index, { apiKeys: [...p.apiKeys, { name: '', key: '' }] })}>{t('listeners.addKey')}</Button>
            </fieldset>
            <fieldset className="space-y-3"><legend className="text-sm font-semibold">{t('listeners.rules')}</legend><p className="text-sm text-muted-foreground">{t('listeners.rulesHint')}</p>
              {(p.rules ?? []).map((rule, r) => <div key={r} className="grid gap-2 sm:grid-cols-2">
                {label(`${p.rowId}-rule-${r}-match`, t('listeners.match'), <Input id={`${id}-${p.rowId}-rule-${r}-match`} required value={rule.match} onChange={e => update(index, { rules: (p.rules ?? []).map((item, i) => i === r ? { ...item, match: e.target.value } : item) })} />)}
                {label(`${p.rowId}-rule-${r}-action`, t('listeners.action'), <ChoiceSelect id={`${id}-${p.rowId}-rule-${r}-action`} className="h-10 rounded-md border bg-background px-3 text-sm" value={rule.action || 'proxy'} onValueChange={value => update(index, { rules: (p.rules ?? []).map((item, i) => i === r ? { ...item, action: value as RuleConfig['action'] } : item) })}>{['proxy', 'direct', 'reject'].map(action => <ChoiceOption key={action} value={action}>{t(`listeners.actions.${action}`)}</ChoiceOption>)}</ChoiceSelect>)}
                {rule.action === 'proxy' && label(`${p.rowId}-rule-${r}-target`, t('listeners.target'), <Input id={`${id}-${p.rowId}-rule-${r}-target`} value={rule.target ?? ''} onChange={e => update(index, { rules: (p.rules ?? []).map((item, i) => i === r ? { ...item, target: e.target.value } : item) })} />)}
                <Button type="button" variant="outline" className="self-end" onClick={() => update(index, { rules: (p.rules ?? []).filter((_, i) => i !== r) })}>{t('listeners.removeRule')}</Button>
              </div>)}<Button type="button" variant="outline" disabled={(p.rules?.length ?? 0) >= 256} onClick={() => update(index, { rules: [...(p.rules ?? []), { match: '', action: 'proxy' }] })}>{t('listeners.addRule')}</Button>
            </fieldset>
            <Button type="button" variant="outline" onClick={() => change(draft.filter((_, i) => i !== index))}>{t('listeners.remove')}</Button>
          </div>
        </Disclosure>)}
        <div className="flex flex-wrap gap-2"><Button type="button" variant="outline" disabled={draft.length >= 32} onClick={add}>{t('listeners.add')}</Button><Button type="submit" disabled={!dirty}>{busy ? t('common.loading') : t('listeners.save')}</Button><Button type="button" variant="ghost" disabled={!dirty} onClick={() => { setDirty(false); setError(''); setSaved(false) }}>{t('listeners.discard')}</Button></div>
      </fieldset>
    </ValidatedForm>
    {error && <p role="alert" className="break-words text-sm text-destructive">{error}</p>}
    {saved && <p role="status" className="text-sm">{t('listeners.saved')}</p>}
  </section>
}
