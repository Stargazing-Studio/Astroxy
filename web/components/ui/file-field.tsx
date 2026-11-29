'use client'

import { ComponentProps, useRef, useState } from 'react'
import { Upload } from 'lucide-react'
import { Button } from './button'
import { useI18n } from '@/lib/i18n'

export function FileField({ onChange, disabled, ...props }: Omit<ComponentProps<'input'>, 'type'>) {
  const { t } = useI18n()
  const input = useRef<HTMLInputElement>(null)
  const [filename, setFilename] = useState('')
  return <div className="flex min-w-0 flex-wrap items-center gap-3">
    <input {...props} ref={input} type="file" disabled={disabled} className="sr-only" tabIndex={-1} onChange={event => {
      setFilename(event.target.files?.[0]?.name || '')
      onChange?.(event)
    }} />
    <Button type="button" variant="outline" disabled={disabled} onClick={() => input.current?.click()}><Upload aria-hidden="true" className="size-4" />{t('controls.chooseFile')}</Button>
    <span className="min-w-0 break-all text-sm text-muted-foreground" aria-live="polite">{filename || t('controls.noFile')}</span>
  </div>
}
