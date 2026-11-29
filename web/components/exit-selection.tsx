'use client'

import { useId } from 'react'
import { useI18n } from '@/lib/i18n'
import { Label } from '@/components/ui/label'
import { Checkbox } from '@/components/ui/checkbox'

export function ExitSelection({ unique, unknown, onUnique, onUnknown, disabled }: {
  unique: boolean; unknown: boolean; onUnique: (value: boolean) => void; onUnknown: (value: boolean) => void; disabled?: boolean
}) {
  const { t } = useI18n()
  const id = useId()
  return <div className="space-y-3">
    <div className="flex items-center gap-2"><Checkbox id={`${id}-unique`} checked={unique} disabled={disabled} onCheckedChange={v => onUnique(v === true)} /><Label htmlFor={`${id}-unique`}>{t('exitSelection.unique')}</Label></div>
    {unique && <div className="flex items-center gap-2"><Checkbox id={`${id}-unknown`} checked={unknown} disabled={disabled} onCheckedChange={v => onUnknown(v === true)} /><Label htmlFor={`${id}-unknown`}>{t('exitSelection.unknown')}</Label></div>}
    <p className="text-sm text-muted-foreground">{t('exitSelection.hint')}</p>
  </div>
}
