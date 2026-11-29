'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { useId } from 'react'
import { useI18n } from '@/lib/i18n'
import { Label } from '@/components/ui/label'

export function ScenarioSelect({ value, options = [], onChange, disabled }: { value: string; options?: string[]; onChange: (value: string) => void; disabled?: boolean }) {
  const id = useId()
  const { t } = useI18n()
  return <div className="space-y-2">
    <Label htmlFor={id}>{t('scenarios.filter')}</Label>
    <ChoiceSelect id={id} value={value} onValueChange={value => onChange(value)} disabled={disabled} className="h-9 w-full rounded-md border border-input bg-background px-3 text-sm">
      <ChoiceOption value="">{t('scenarios.any')}</ChoiceOption>
      {value && !options.includes(value) && <ChoiceOption value={value}>{value} · {t('scenarios.missing')}</ChoiceOption>}
      {options.map(name => <ChoiceOption key={name} value={name}>{name}</ChoiceOption>)}
    </ChoiceSelect>
    <p className="text-sm text-muted-foreground">{t('scenarios.filterHint')}</p>
  </div>
}
