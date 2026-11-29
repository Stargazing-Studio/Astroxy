'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { useId } from 'react'
import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'

export function SelectionSelect({ value, onChange, groupsOnly = false, disabled = false }: { value: string; onChange: (value: string) => void; groupsOnly?: boolean; disabled?: boolean }) {
  const { t } = useI18n()
  const id = useId()
  const records = useFetch(signal => api.selections.list(signal), [])
  const items = records.data?.items.filter(r => !groupsOnly || r.kind === 'group') ?? []
  return <div className="space-y-1.5">
    <label htmlFor={id} className="text-sm font-medium">{t(groupsOnly ? 'selections.group' : 'selections.saved')}</label>
    <ChoiceSelect id={id} value={value} onValueChange={value => onChange(value)} disabled={disabled || records.loading || !!records.error} className="h-10 w-full rounded-md border border-input bg-background px-3 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
      <ChoiceOption value="">{t('selections.none')}</ChoiceOption>
      {value && !items.some(r => r.id === value) && <ChoiceOption value={value}>{t('selections.missing')}</ChoiceOption>}
      {items.map(r => <ChoiceOption key={r.id} value={r.id}>{r.name}</ChoiceOption>)}
    </ChoiceSelect>
    {records.error && <p role="alert" className="text-sm text-destructive">{records.error} <Button variant="ghost" size="sm" onClick={records.refresh}>{t('common.retry')}</Button></p>}
  </div>
}
