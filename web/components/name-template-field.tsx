'use client'

import { useId } from 'react'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useI18n } from '@/lib/i18n'

export function NameTemplateField({ value, onChange, disabled }: { value: string; onChange: (value: string) => void; disabled?: boolean }) {
  const { t } = useI18n()
  const id = useId()
  return <div className="space-y-1.5">
    <Label htmlFor={id}>{t('nodeNaming.label')}</Label>
    <Input id={id} value={value} onChange={e => onChange(e.target.value)} maxLength={240} disabled={disabled} placeholder="{{cc}} | {{ip_type}} | {{latency}}ms | {{seq}}" aria-describedby={`${id}-hint`} />
    <p id={`${id}-hint`} className="text-xs text-muted-foreground">{t('nodeNaming.hint')} <code>{'{{flag}} {{cc}} {{ip_type}} {{latency}} {{seq}} {{name}}'}</code></p>
  </div>
}
