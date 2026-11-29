'use client'

import { ComponentProps, useId, useState } from 'react'
import { AlertCircle } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

type Field = HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement

function focusField(field: Field) {
  let parent = field.parentElement
  while (parent) {
    if (parent instanceof HTMLDetailsElement) parent.open = true
    parent = parent.parentElement
  }
  field.focus()
}

export function validateForm(form: HTMLFormElement | null) {
  if (!form) return false
  const valid = form.checkValidity()
  if (!valid) {
    const first = form.querySelector<Field>('input:invalid, textarea:invalid, select:invalid')
    if (first) focusField(first)
  }
  return valid
}

export function ValidatedForm({ children, onSubmit, onInput, onInvalid, ...props }: ComponentProps<'form'>) {
  const { t } = useI18n()
  const id = useId()
  const [errors, setErrors] = useState<{ field: Field; message: string }[]>([])
  return <form {...props} noValidate onInvalid={event => {
    event.preventDefault()
    onInvalid?.(event)
    const field = event.target as Field
    const validity = field.validity
    const label = field.labels?.[0]?.cloneNode(true) as HTMLElement | undefined
    label?.querySelectorAll('input, textarea, select, button').forEach(node => node.remove())
    const name = field.getAttribute('aria-label') || label?.textContent?.trim() || field.getAttribute('placeholder') || t('controls.field')
    const reason = validity.customError ? field.validationMessage
      : validity.valueMissing ? t('controls.required')
      : validity.rangeUnderflow ? t('controls.min', { value: field.getAttribute('min') || '' })
      : validity.rangeOverflow ? t('controls.max', { value: field.getAttribute('max') || '' })
      : validity.typeMismatch && field.type === 'url' ? t('controls.url')
      : validity.typeMismatch && field.type === 'email' ? t('controls.email')
      : validity.stepMismatch || validity.badInput ? t('controls.number')
      : t('controls.format')
    field.setAttribute('aria-invalid', 'true')
    const descriptions = new Set((field.getAttribute('aria-describedby') || '').split(' ').filter(Boolean))
    descriptions.add(id)
    field.setAttribute('aria-describedby', [...descriptions].join(' '))
    setErrors(current => [...current.filter(error => error.field !== field), { field, message: `${name}: ${reason}` }])
  }} onInput={event => {
    const field = event.target as Field
    if (field.validity?.valid) {
      field.removeAttribute('aria-invalid')
      const described = (field.getAttribute('aria-describedby') || '').split(' ').filter(value => value !== id).join(' ')
      if (described) field.setAttribute('aria-describedby', described)
      else field.removeAttribute('aria-describedby')
      setErrors(current => current.filter(error => error.field !== field))
    }
    onInput?.(event)
  }} onSubmit={event => {
    setErrors([])
    if (!validateForm(event.currentTarget)) { event.preventDefault(); return }
    onSubmit?.(event)
  }}>
    {children}
    {errors.length > 0 && <div id={id} role="alert" className="mt-3 rounded-lg border border-destructive/30 bg-destructive/5 p-3 text-sm text-destructive">
      <p className="flex items-center gap-2 font-medium"><AlertCircle aria-hidden="true" className="size-4" />{t('controls.fixFields')}</p>
      <ul className="mt-2 space-y-1">{errors.map((error, index) => <li key={index}><button type="button" onClick={() => focusField(error.field)} className="text-left underline-offset-4 hover:underline focus-visible:underline focus-visible:outline-none">{error.message}</button></li>)}</ul>
    </div>}
  </form>
}
