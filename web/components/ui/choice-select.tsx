'use client'

import { ComponentProps, ReactNode } from 'react'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from './select'
import { cn } from '@/lib/utils'

type Props = Omit<ComponentProps<typeof SelectTrigger>, 'value' | 'onChange'> & {
  value: string
  onValueChange: (value: string) => void
  children: ReactNode
  name?: string
}

export function ChoiceSelect({ value, onValueChange, children, name, className, disabled, ...props }: Props) {
  return <Select value={`value:${value}`} onValueChange={next => onValueChange(next.slice(6))} disabled={disabled}>
    <SelectTrigger {...props} disabled={disabled} className={cn('h-10 w-full min-w-0 bg-background text-left', className)}>
      <SelectValue />
    </SelectTrigger>
    <SelectContent className="max-h-[min(18rem,var(--radix-select-content-available-height))] max-w-[calc(100vw-2rem)]">
      {children}
    </SelectContent>
    {name && <input type="hidden" name={name} value={value} disabled={disabled} />}
  </Select>
}

export function ChoiceOption({ value, children, ...props }: ComponentProps<typeof SelectItem>) {
  return <SelectItem {...props} data-value={value} value={`value:${value}`} className={cn('min-h-9 whitespace-normal break-words', props.className)}>{children}</SelectItem>
}
