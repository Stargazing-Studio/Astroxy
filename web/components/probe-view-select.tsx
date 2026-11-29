'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { useId } from 'react'
import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { Label } from '@/components/ui/label'
import { Button } from '@/components/ui/button'

export function ProbeViewSelect({ value, onChange, disabled }: { value: string; onChange: (value: string) => void; disabled?: boolean }) {
  const { t } = useI18n()
  const id = useId()
  const agents = useFetch(signal => api.probes.list(signal), [], { pollMs: 30000 })
  return <div className="space-y-2">
    <Label htmlFor={id}>{t('probeView.label')}</Label>
    <ChoiceSelect id={id} value={value} disabled={disabled} onValueChange={value => onChange(value)} className="h-9 w-full rounded-md border border-input bg-background px-3 text-sm">
      <ChoiceOption value="local">{t('probeView.local')}</ChoiceOption>
      {value !== 'local' && !agents.data?.some(a => a.id === value) && <ChoiceOption value={value}>{t('probeView.unavailable')}</ChoiceOption>}
      {agents.data?.map(a => <ChoiceOption key={a.id} value={a.id} disabled={!a.enabled}>{a.name} · {a.region || t('probes.noRegion')}{!a.enabled ? ` · ${t('probes.states.disabled')}` : ''}</ChoiceOption>)}
    </ChoiceSelect>
    {agents.error && <div role="alert" className="text-sm text-destructive">{t('probeView.loadFailed')} <Button type="button" variant="link" onClick={() => void agents.refresh()}>{t('common.retry')}</Button></div>}
    <p className="text-sm text-muted-foreground">{t('probeView.hint')}</p>
  </div>
}
