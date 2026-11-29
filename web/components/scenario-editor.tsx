'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { useId } from 'react'
import type { ScenarioTemplate } from '@/lib/types'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

export function ScenarioEditor({ value, onChange }: { value: ScenarioTemplate[]; onChange: (value: ScenarioTemplate[]) => void }) {
  const id = useId()
  const { t } = useI18n()
  const update = (index: number, patch: Partial<ScenarioTemplate>) => onChange(value.map((item, i) => i === index ? { ...item, ...patch } : item))
  return <div className="space-y-4">
    <p className="text-sm text-muted-foreground">{t('scenarios.hint')}</p>
    {value.map((item, index) => <fieldset key={index} className="space-y-3 border-t pt-4">
      <legend className="px-1 text-sm font-medium">{item.name || t('scenarios.new')}</legend>
      <div className="grid gap-3 sm:grid-cols-2">
        {(['name', 'url', 'successText', 'regionBlockedText'] as const).map(field => <div className="min-w-0 space-y-1" key={field}><label className="text-sm font-medium" htmlFor={`${id}-${index}-${field}`}>{t(`scenarios.${field}`)}</label><Input id={`${id}-${index}-${field}`} value={item[field]} type={field === 'url' ? 'url' : 'text'} maxLength={field === 'name' ? 64 : field === 'url' ? 2048 : 1024} onChange={e => update(index, { [field]: e.target.value })} /></div>)}
        <div className="space-y-1"><label className="text-sm font-medium" htmlFor={`${id}-${index}-kind`}>{t('scenarios.kind')}</label><ChoiceSelect id={`${id}-${index}-kind`} className="h-10 w-full rounded-md border bg-background px-3 text-sm" value={item.kind} onValueChange={value => update(index, { kind: value as ScenarioTemplate['kind'] })}><ChoiceOption value="http">{t('scenarios.http')}</ChoiceOption><ChoiceOption value="request_echo">{t('scenarios.echo')}</ChoiceOption></ChoiceSelect></div>
        {(['successStatus', 'timeoutSeconds', 'ttlSeconds'] as const).map(field => <div key={field} className="space-y-1"><label className="text-sm font-medium" htmlFor={`${id}-${index}-${field}`}>{t(`scenarios.${field}`)}</label><Input id={`${id}-${index}-${field}`} type="number" step={1} min={field === 'ttlSeconds' ? 60 : field === 'timeoutSeconds' ? 1 : 0} max={field === 'ttlSeconds' ? 86400 : field === 'timeoutSeconds' ? 15 : 299} value={Number.isNaN(item[field]) ? '' : item[field]} onChange={e => update(index, { [field]: e.target.value === '' ? NaN : Number(e.target.value) })} /></div>)}
      </div>
      {item.kind === 'request_echo' && <p className="text-sm text-muted-foreground">{t('scenarios.echoHint')}</p>}
      <Button type="button" variant="outline" onClick={() => onChange(value.filter((_, i) => i !== index))}>{t('scenarios.remove')}</Button>
    </fieldset>)}
    <Button type="button" variant="outline" disabled={value.length >= 4} onClick={() => onChange([...value, { name: '', url: '', kind: 'http', successStatus: 0, successText: '', regionBlockedText: '', timeoutSeconds: 5, ttlSeconds: 900 }])}>{t('scenarios.add')}</Button>
  </div>
}

export function scenarioDraftValid(plans: ScenarioTemplate[]) {
  const bytes = (value: string) => new TextEncoder().encode(value).length
  return plans.length <= 4 && new Set(plans.map(p => p.name)).size === plans.length && plans.reduce((sum, p) => sum + p.timeoutSeconds, 0) <= 30 && plans.every(p => {
    let url: URL
    try { url = new URL(p.url) } catch { return false }
    return p.name.trim() && bytes(p.name) <= 64 && bytes(p.url) <= 2048 && !url.username && !url.password && !url.hash && ['http:', 'https:'].includes(url.protocol) &&
      ['http', 'request_echo'].includes(p.kind) && (p.kind !== 'request_echo' || url.protocol === 'https:') &&
      [p.successStatus, p.timeoutSeconds, p.ttlSeconds].every(Number.isInteger) && (p.successStatus === 0 || p.successStatus >= 200 && p.successStatus <= 299) &&
      p.timeoutSeconds >= 1 && p.timeoutSeconds <= 15 && p.ttlSeconds >= 60 && p.ttlSeconds <= 86400 && bytes(p.successText) <= 1024 && bytes(p.regionBlockedText) <= 1024
  })
}
