'use client'

import { ValidatedForm } from '@/components/ui/validated-form'
import { useState } from 'react'
import Link from 'next/link'
import { api } from '@/lib/api'
import { SelectionSpec } from '@/lib/types'
import { useI18n } from '@/lib/i18n'
import { Input } from '@/components/ui/input'
import { Button } from '@/components/ui/button'

export function SaveView({ spec }: { spec: SelectionSpec }) {
  const { t } = useI18n()
  const [name, setName] = useState('')
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState('')
  if (!open) return <Button variant="outline" size="sm" onClick={() => setOpen(true)}>{t('selections.saveCurrent')}</Button>
  return <ValidatedForm className="flex flex-wrap items-end gap-2" onSubmit={async e => { e.preventDefault(); if (busy) return; setBusy(true); setError(''); setSaved(''); try { await api.selections.save({ id: '', owner: '', version: 0, name, kind: 'view', spec }); setSaved(name); setName('') } catch (err) { setError(err instanceof Error ? err.message : t('selections.failed')) } finally { setBusy(false) } }}>
    <label className="grid gap-1 text-sm">{t('selections.name')}<Input value={name} maxLength={80} required disabled={busy} onChange={e => setName(e.target.value)} /></label>
    <Button type="submit" disabled={busy}>{t('common.save')}</Button><Button type="button" variant="ghost" disabled={busy} onClick={() => setOpen(false)}>{t('common.cancel')}</Button>
    {error && <p role="alert" className="w-full text-sm text-destructive">{error}</p>}
    {saved && <p role="status" className="w-full text-sm">{t('selections.savedName', { name: saved })} <Link className="text-primary underline" href="/groups">{t('selections.manage')}</Link></p>}
  </ValidatedForm>
}
