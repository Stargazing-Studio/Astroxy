'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { Checkbox } from '@/components/ui/checkbox'
import { useId, useState } from 'react'
import { api } from '@/lib/api'
import type { AlertSettings, AlertDelivery } from '@/lib/types'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useFetch } from '@/hooks/use-fetch'

export function AlertsEditor({ value, onChange }: { value: AlertSettings; onChange: (value: AlertSettings) => void }) {
  const id = useId()
  const { t } = useI18n()
  const [deliveries, setDeliveries] = useState<AlertDelivery[] | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
	const sourceOptions = useFetch(signal => value.rules.some(r => r.kind === 'source_failures') ? api.sources.list(signal) : Promise.resolve([]), [value.rules.some(r => r.kind === 'source_failures')])
	const probeOptions = useFetch(signal => value.rules.some(r => r.kind === 'probe_offline') ? api.probes.list(signal) : Promise.resolve([]), [value.rules.some(r => r.kind === 'probe_offline')])
  const update = (index: number, patch: Partial<AlertSettings['rules'][number]>) => onChange({ ...value, rules: value.rules.map((rule, i) => i === index ? { ...rule, ...patch } : rule) })
  const refresh = async () => {
    if (busy) return
    setBusy(true); setError('')
    try { const response = await api.alerts.status(); setDeliveries(response.items ?? []); setError(response.error || '') } catch (e) { setError(e instanceof Error ? e.message : t('alerts.loadFailed')) } finally { setBusy(false) }
  }
  return <div className="space-y-4">
    <label className="flex items-center gap-2 text-sm"><Checkbox  checked={value.enabled} onCheckedChange={checked => onChange({ ...value, enabled: (checked === true) })} />{t('alerts.enabled')}</label>
    <div className="space-y-2"><label htmlFor={`${id}-url`} className="text-sm font-medium">{t('alerts.url')}</label><Input id={`${id}-url`} type="url" autoComplete="off" value={value.url} onChange={e => onChange({ ...value, url: e.target.value })} /><p className="text-sm text-muted-foreground">{t('alerts.hint')}</p></div>
    {value.rules.map((rule, index) => <fieldset key={index} className="space-y-3 border-t pt-4"><legend className="px-1 text-sm font-medium">{rule.name || t('alerts.newRule')}</legend>
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="space-y-1"><label htmlFor={`${id}-${index}-name`} className="text-sm font-medium">{t('alerts.name')}</label><Input id={`${id}-${index}-name`} value={rule.name} maxLength={64} onChange={e => update(index, { name: e.target.value })} /></div>
        <div className="space-y-1"><label htmlFor={`${id}-${index}-kind`} className="text-sm font-medium">{t('alerts.kind')}</label><ChoiceSelect id={`${id}-${index}-kind`} className="h-10 w-full rounded-md border bg-background px-3 text-sm" value={rule.kind} onValueChange={value => update(index, { kind: value as typeof rule.kind })}>{(['pool_low', 'source_failures', 'probe_offline'] as const).map(kind => <ChoiceOption key={kind} value={kind}>{t(`alerts.kinds.${kind}`)}</ChoiceOption>)}</ChoiceSelect></div>
        {(rule.kind === 'pool_low' ? ['country', 'tag'] as const : []).map(field => <div key={field} className="space-y-1"><label htmlFor={`${id}-${index}-${field}`} className="text-sm font-medium">{t(`alerts.${field}`)}</label><Input id={`${id}-${index}-${field}`} value={rule[field]} onChange={e => update(index, { [field]: e.target.value })} /></div>)}
        {rule.kind !== 'pool_low' && <div className="space-y-1"><label htmlFor={`${id}-${index}-object`} className="text-sm font-medium">{t('alerts.objectId')}</label><ChoiceSelect id={`${id}-${index}-object`} className="h-10 w-full rounded-md border bg-background px-3 text-sm" value={rule.objectId} onValueChange={value => update(index, { objectId: value })}><ChoiceOption value="">{t('alerts.choose')}</ChoiceOption>{rule.objectId && !(rule.kind === 'source_failures' ? sourceOptions.data : probeOptions.data)?.some(x => x.id === rule.objectId) && <ChoiceOption value={rule.objectId}>{rule.objectId} · {t('alerts.unavailable')}</ChoiceOption>}{(rule.kind === 'source_failures' ? sourceOptions.data : probeOptions.data)?.map(item => <ChoiceOption key={item.id} value={item.id}>{item.name}</ChoiceOption>)}</ChoiceSelect></div>}
        {(['threshold', 'forSeconds'] as const).map(field => <div key={field} className="space-y-1"><label htmlFor={`${id}-${index}-${field}`} className="text-sm font-medium">{field === 'threshold' ? t(`alerts.thresholds.${rule.kind}`) : t('alerts.duration')}</label><Input id={`${id}-${index}-${field}`} type="number" min={field === 'threshold' ? 1 : 0} max={field === 'threshold' ? 1000000 : 86400} step={1} value={Number.isNaN(rule[field]) ? '' : rule[field]} onChange={e => update(index, { [field]: e.target.value === '' ? NaN : Number(e.target.value) })} /></div>)}
      </div><Button type="button" variant="outline" onClick={() => onChange({ ...value, rules: value.rules.filter((_, i) => i !== index) })}>{t('alerts.remove')}</Button>
    </fieldset>)}
    <div className="flex flex-wrap gap-2"><Button type="button" variant="outline" disabled={value.rules.length >= 16} onClick={() => onChange({ ...value, rules: [...value.rules, { name: '', kind: 'pool_low', objectId: '', country: '', tag: '', threshold: 5, forSeconds: 60 }] })}>{t('alerts.add')}</Button><Button type="button" variant="outline" disabled={busy} onClick={() => void refresh()}>{busy ? t('common.loading') : t('alerts.status')}</Button></div>
    {error && <p role="alert" className="break-words text-sm text-destructive">{error}</p>}
    {(sourceOptions.error || probeOptions.error) && <p role="alert" className="text-sm text-destructive">{t('alerts.loadFailed')} <Button type="button" variant="link" onClick={() => { void sourceOptions.refresh(); void probeOptions.refresh() }}>{t('common.retry')}</Button></p>}
    {deliveries?.length === 0 && <p className="text-sm text-muted-foreground">{t('alerts.empty')}</p>}
    {deliveries?.map(d => <div key={d.event.id} className="space-y-1 border-t pt-3 text-sm"><p>{d.event.rule} · {t(`alerts.events.${d.event.state}`)} · {t(`alerts.states.${d.state}`)}</p><p className="text-muted-foreground">{new Date(d.event.at).toLocaleString()} · {t('alerts.attempts', { count: d.attempts })}</p>{d.error && <p className="break-words text-destructive">{d.error}</p>}</div>)}
  </div>
}

export function alertDraftValid(value?: AlertSettings) {
  return !value || value.rules.every(r => r.name.trim() && Number.isSafeInteger(r.threshold) && Number.isSafeInteger(r.forSeconds))
}
