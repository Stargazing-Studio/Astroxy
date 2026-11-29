'use client'

import { ComponentProps, useEffect, useRef, useState } from 'react'
import { CalendarDays } from 'lucide-react'
import { enUS, zhCN } from 'date-fns/locale'
import { Calendar } from './calendar'
import { Input } from './input'
import { Button } from './button'
import { Popover, PopoverContent, PopoverTrigger } from './popover'
import { ChoiceOption, ChoiceSelect } from './choice-select'
import { useI18n } from '@/lib/i18n'
import { useUnsavedChanges } from '@/lib/navigation-guard'

type Props = Omit<ComponentProps<typeof Input>, 'value' | 'onChange' | 'type'> & {
  value: string
  onValueChange: (value: string) => void
  withTime?: boolean
}

export function parseCalendarDate(value: string) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return undefined
  const [year, month, day] = value.split('-').map(Number)
  const date = new Date(0)
  date.setFullYear(year, month - 1, day)
  date.setHours(0, 0, 0, 0)
  return year >= 1 && date.getFullYear() === year && date.getMonth() === month - 1 && date.getDate() === day ? date : undefined
}

const pad = (value: number) => String(value).padStart(2, '0')
const dateText = (date: Date) => `${String(date.getFullYear()).padStart(4, '0')}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`

export function DateField({ value, onValueChange, withTime = false, disabled, readOnly, ...props }: Props) {
  const { t, locale } = useI18n()
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState(value)
  useUnsavedChanges(draft !== value)
  const input = useRef<HTMLInputElement>(null)
  useEffect(() => { setDraft(value) }, [value])
  const selected = parseCalendarDate(draft.slice(0, 10))
  const time = /^\d{2}:\d{2}$/.test(draft.slice(11, 16)) ? draft.slice(11, 16) : '00:00'
  const isValid = (text: string) => !text || (!!parseCalendarDate(text.slice(0, 10)) && (withTime ? /^\d{4}-\d{2}-\d{2}T([01]\d|2[0-3]):[0-5]\d$/.test(text) : text.length === 10))
  const valid = isValid(draft)
  useEffect(() => {
    input.current?.setCustomValidity(valid ? '' : t(withTime ? 'controls.dateTimeFormat' : 'controls.dateFormat'))
    if (valid) input.current?.dispatchEvent(new Event('input', { bubbles: true }))
  }, [valid, draft, withTime, t])
  const change = (text: string) => {
    setDraft(text)
    input.current?.setCustomValidity(isValid(text) ? '' : t(withTime ? 'controls.dateTimeFormat' : 'controls.dateFormat'))
    if (isValid(text)) onValueChange(text)
  }
  const update = (date: Date | undefined, nextTime = time) => change(date ? `${dateText(date)}${withTime ? `T${nextTime}` : ''}` : '')
  return <div className="relative min-w-0">
    <Input {...props} ref={input} type="text" disabled={disabled} readOnly={readOnly} value={draft.replace('T', ' ')} placeholder={withTime ? 'YYYY-MM-DD HH:mm' : 'YYYY-MM-DD'} className={`pr-10 ${props.className || ''}`} onChange={event => change(event.target.value.replace(' ', 'T'))} />
    <Popover open={open} onOpenChange={next => { if (!input.current?.matches(':disabled') && !readOnly) setOpen(next) }}>
      <PopoverTrigger asChild><Button type="button" variant="ghost" size="icon" disabled={disabled || readOnly} className="absolute right-0 top-0 h-9 w-9" aria-label={t('controls.chooseDate')}><CalendarDays className="size-4" /></Button></PopoverTrigger>
      <PopoverContent align="end" className="w-auto max-w-[calc(100vw-2rem)] p-0">
        <Calendar mode="single" selected={selected} defaultMonth={selected} locale={locale === 'zh-CN' ? zhCN : enUS} onSelect={date => { update(date); if (!withTime) setOpen(false) }} />
        {withTime && <div className="grid grid-cols-2 gap-2 border-t p-3">
          <ChoiceSelect aria-label={t('controls.hour')} value={time.slice(0, 2)} disabled={!selected} onValueChange={hour => update(selected, `${hour}:${time.slice(3)}`)}>{Array.from({ length: 24 }, (_, hour) => <ChoiceOption key={hour} value={pad(hour)}>{pad(hour)}</ChoiceOption>)}</ChoiceSelect>
          <ChoiceSelect aria-label={t('controls.minute')} value={time.slice(3)} disabled={!selected} onValueChange={minute => update(selected, `${time.slice(0, 2)}:${minute}`)}>{Array.from({ length: 60 }, (_, minute) => <ChoiceOption key={minute} value={pad(minute)}>{pad(minute)}</ChoiceOption>)}</ChoiceSelect>
        </div>}
        <div className="flex items-center justify-between gap-2 border-t p-2">
          <Button type="button" variant="ghost" size="sm" onClick={() => { update(new Date()); if (!withTime) setOpen(false) }}>{t('controls.today')}</Button>
          <Button type="button" variant="ghost" size="sm" onClick={() => { change(''); setOpen(false) }}>{t('controls.clear')}</Button>
          <Button type="button" size="sm" onClick={() => setOpen(false)}>{t('common.confirm')}</Button>
        </div>
      </PopoverContent>
    </Popover>
  </div>
}
