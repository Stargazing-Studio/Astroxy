'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { DateField } from '@/components/ui/date-field'
import { useId } from 'react'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { AssetMetadata } from '@/lib/types'
import { useI18n } from '@/lib/i18n'

export function AssetFields({ value, onChange, disabled }: { value: AssetMetadata; onChange: (value: AssetMetadata) => void; disabled?: boolean }) {
  const { t } = useI18n()
  const id = useId()
  return <fieldset disabled={disabled} className="space-y-3">
    <legend className="mb-2 text-sm font-medium">{t('assets.title')}</legend>
    <p className="text-xs text-muted-foreground">{t('assets.hint')}</p>
    <div className="grid gap-3 sm:grid-cols-2">
      <label className="grid gap-1.5 text-sm">{t('assets.vendor')}<Input value={value.vendor ?? ''} maxLength={120} onChange={e => onChange({ ...value, vendor: e.target.value })} /></label>
      <label className="grid gap-1.5 text-sm">{t('assets.expiry')}<DateField  value={value.expiresAt?.slice(0, 10) ?? ''} onValueChange={nextValue => onChange({ ...value, expiresAt: nextValue ? `${nextValue}T23:59:59Z` : '' })} /></label>
      <label className="grid gap-1.5 text-sm">{t('assets.cost')}<Input type="number" min={0} step={1} value={value.costMinor ?? ''} onChange={e => onChange({ ...value, costMinor: e.target.value ? Number(e.target.value) : undefined })} aria-describedby={`${id}-cost`} /></label>
      <label className="grid gap-1.5 text-sm">{t('assets.currency')}<Input value={value.currency ?? ''} placeholder="CNY / USD / JPY" maxLength={3} onChange={e => onChange({ ...value, currency: e.target.value.toUpperCase() })} /></label>
      <label className="grid gap-1.5 text-sm">{t('assets.cycle')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3 text-sm" value={value.billingCycle ?? ''} onValueChange={nextValue => onChange({ ...value, billingCycle: nextValue })}><ChoiceOption value="">{t('assets.unset')}</ChoiceOption>{['once', 'monthly', 'yearly'].map(c => <ChoiceOption key={c} value={c}>{t(`assets.${c}`)}</ChoiceOption>)}</ChoiceSelect></label>
    </div>
    <p id={`${id}-cost`} className="text-xs text-muted-foreground">{t('assets.costHint')}</p>
    <label className="grid gap-1.5 text-sm">{t('assets.notes')}<Textarea value={value.notes ?? ''} maxLength={2000} onChange={e => onChange({ ...value, notes: e.target.value })} /></label>
  </fieldset>
}
