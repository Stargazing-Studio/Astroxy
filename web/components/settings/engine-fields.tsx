'use client'

import { Checkbox } from '@/components/ui/checkbox'
import { useId } from 'react'
import { useI18n } from '@/lib/i18n'
import { Input } from '@/components/ui/input'
import type { EngineSettings } from '@/lib/types'

export function EngineFields({ value, onChange }: { value: EngineSettings; onChange: (value: EngineSettings) => void }) {
  const id = useId()
  const { t } = useI18n()
  return <div className="space-y-4">
    <label className="flex items-center gap-2 text-sm"><Checkbox  checked={value.enabled} onCheckedChange={checked => onChange({ ...value, enabled: (checked === true), maxProcesses: value.maxProcesses || 2, batchSize: value.batchSize || 64 })} />{t('engine.enabled')}</label>
    <p className="text-sm text-muted-foreground">{t('engine.hint')}</p>
    <fieldset disabled={!value.enabled} className="space-y-3">
      <div className="space-y-1"><label htmlFor={`${id}-path`} className="text-sm font-medium">{t('engine.path')}</label><Input id={`${id}-path`} value={value.path} onChange={e => onChange({ ...value, path: e.target.value })} /></div>
      <div className="space-y-1"><label htmlFor={`${id}-xray`} className="text-sm font-medium">{t('engine.xrayPath')}</label><Input id={`${id}-xray`} value={value.xrayPath ?? ''} onChange={e => onChange({ ...value, xrayPath: e.target.value })} /></div>
      <div className="grid gap-3 sm:grid-cols-2">{(['maxProcesses', 'batchSize'] as const).map(field => <div key={field} className="space-y-1"><label htmlFor={`${id}-${field}`} className="text-sm font-medium">{t(`engine.${field}`)}</label><Input id={`${id}-${field}`} type="number" min={1} max={field === 'maxProcesses' ? 4 : 128} step={1} value={Number.isNaN(value[field]) ? '' : value[field] || (value.enabled ? 0 : field === 'maxProcesses' ? 2 : 64)} onChange={e => onChange({ ...value, [field]: e.target.value === '' ? NaN : Number(e.target.value) })} /></div>)}</div>
    </fieldset>
  </div>
}
