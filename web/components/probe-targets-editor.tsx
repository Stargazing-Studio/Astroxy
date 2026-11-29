'use client'

import { useId } from 'react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { useI18n } from '@/lib/i18n'
import type { ProbeTarget } from '@/lib/types'

export function ProbeTargetsEditor({ value, onChange, showTitle = true }: { value: ProbeTarget[]; onChange: (value: ProbeTarget[]) => void; showTitle?: boolean }) {
  const { t } = useI18n()
  const id = useId()
  const change = (index: number, patch: Partial<ProbeTarget>) => onChange(value.map((item, i) => i === index ? { ...item, ...patch } : item))
  return <div className="space-y-4 py-4">
    <div>{showTitle && <h4 className="text-sm font-medium">{t('checks.targetsTitle')}</h4>}<p className="mt-1 text-sm text-muted-foreground">{t('checks.targetsHint')}</p></div>
    {value.map((target, i) => <fieldset key={i} className="space-y-3 rounded-lg border p-4">
      <legend className="px-1 text-sm">{t('checks.targetNumber', { number: i + 1 })}</legend>
      <div className="grid gap-3 sm:grid-cols-[1fr_140px]">
        <div className="space-y-1"><Label htmlFor={`${id}-${i}-url`}>{t('checks.url')}</Label><Input id={`${id}-${i}-url`} value={target.url} type="url" maxLength={2048} onChange={e => change(i, { url: e.target.value })} /></div>
        <div className="space-y-1"><Label htmlFor={`${id}-${i}-status`}>{t('checks.status')}</Label><Input id={`${id}-${i}-status`} value={target.status} type="number" min={0} max={299} step={1} onChange={e => change(i, { status: Number(e.target.value) })} /></div>
      </div>
      <p className="text-sm text-muted-foreground">{t('checks.statusHint')}</p>
      <div className="space-y-1"><Label htmlFor={`${id}-${i}-body`}>{t('checks.body')}</Label><Textarea id={`${id}-${i}-body`} rows={2} maxLength={4096} value={target.bodyContains} onChange={e => change(i, { bodyContains: e.target.value })} /></div>
      <Button type="button" variant="outline" size="sm" onClick={() => onChange(value.filter((_, n) => n !== i))}>{t('checks.removeTarget', { number: i + 1 })}</Button>
    </fieldset>)}
    <Button type="button" variant="outline" disabled={value.length >= 6} onClick={() => onChange([...value, { url: '', status: 204, bodyContains: '' }])}>{t('checks.addTarget')}</Button>
  </div>
}
