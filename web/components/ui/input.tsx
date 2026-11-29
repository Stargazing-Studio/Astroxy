'use client'

import * as React from 'react'
import { ChevronDown, ChevronUp } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

import { cn } from '@/lib/utils'

function Input({ className, type, ...props }: React.ComponentProps<'input'>) {
  if (type === 'number') return <NumberInput {...props} className={className} />
  return (
    <input
      type={type}
      data-slot="input"
      className={cn(
        'file:text-foreground placeholder:text-muted-foreground selection:bg-primary selection:text-primary-foreground dark:bg-input/30 border-input h-9 w-full min-w-0 rounded-md border bg-transparent px-3 py-1 text-base shadow-xs transition-[color,box-shadow] outline-none file:inline-flex file:h-7 file:border-0 file:bg-transparent file:text-sm file:font-medium disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50 md:text-sm',
        'focus-visible:border-ring focus-visible:ring-ring/50 focus-visible:ring-[3px]',
        'aria-invalid:ring-destructive/20 dark:aria-invalid:ring-destructive/40 aria-invalid:border-destructive',
        className,
      )}
      {...props}
    />
  )
}

function NumberInput({ className, ref, ...props }: React.ComponentProps<'input'>) {
  const input = React.useRef<HTMLInputElement | null>(null)
  const { t } = useI18n()
  const step = (direction: 1 | -1) => {
    const field = input.current
    if (!field || field.matches(':disabled') || field.readOnly) return
    if (field.step === 'any') return
    if (direction > 0) field.stepUp()
    else field.stepDown()
    field.dispatchEvent(new Event('input', { bubbles: true }))
    field.focus()
  }
  return <div className="relative min-w-0 w-full">
    <input {...props} type="number" data-slot="input" ref={element => {
      input.current = element
      if (typeof ref === 'function') return ref(element)
      if (ref) ref.current = element
    }} className={cn('h-9 w-full min-w-0 [appearance:textfield] rounded-md border border-input bg-transparent px-3 py-1 pr-9 text-base shadow-xs outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 aria-invalid:border-destructive disabled:cursor-not-allowed disabled:opacity-50 dark:bg-input/30 md:text-sm [&::-webkit-inner-spin-button]:appearance-none [&::-webkit-outer-spin-button]:appearance-none', className)} />
    {props.step !== 'any' && <div className="absolute inset-y-px right-px flex w-7 flex-col overflow-hidden rounded-r-md border-l border-input">
      <button type="button" tabIndex={-1} disabled={props.disabled || props.readOnly} aria-label={t('controls.increase')} onClick={() => step(1)} className="flex flex-1 items-center justify-center text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"><ChevronUp aria-hidden="true" className="size-3" /></button>
      <button type="button" tabIndex={-1} disabled={props.disabled || props.readOnly} aria-label={t('controls.decrease')} onClick={() => step(-1)} className="flex flex-1 items-center justify-center border-t border-input text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"><ChevronDown aria-hidden="true" className="size-3" /></button>
    </div>}
  </div>
}

export { Input }
