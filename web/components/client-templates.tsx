'use client'

import { useEffect, useId, useRef, useState } from 'react'
import { useFetch } from '@/hooks/use-fetch'
import { api } from '@/lib/api'
import { useUnsavedChanges } from '@/lib/navigation-guard'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { FileField } from '@/components/ui/file-field'

export function ClientTemplates() {
  const { t } = useI18n()
  const id = useId()
  const loaded = useFetch(signal => api.config.get(signal), [])
  const [draft, setDraft] = useState({ singBox: '', mihomo: '' })
  const [dirty, setDirty] = useState(false)
  const dirtyRef = useRef(false)
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  useUnsavedChanges(dirty)
  useEffect(() => { if (loaded.data && !dirtyRef.current) setDraft(loaded.data.subscriptionTemplates ?? { singBox: '', mihomo: '' }) }, [loaded.data])
  const change = (format: 'singBox' | 'mihomo', value: string) => { setDraft(old => ({ ...old, [format]: value })); dirtyRef.current = true; setDirty(true); setMessage(''); setError('') }
  const upload = async (format: 'singBox' | 'mihomo', file?: File) => {
    if (!file) return
    if (file.size > 128 * 1024) { setError(t('clientTemplates.size')); return }
    try { change(format, await file.text()) } catch { setError(t('clientTemplates.readFailed')) }
  }
  const save = async () => {
    if (saving || !dirty) return
    setSaving(true); setError(''); setMessage('')
    try {
      await api.config.save({ subscriptionTemplates: draft })
      loaded.setData({ ...loaded.data!, subscriptionTemplates: draft })
      dirtyRef.current = false; setDirty(false); setMessage(t('clientTemplates.saved'))
    } catch (err) { setError(err instanceof Error ? err.message : t('clientTemplates.failed')) }
    finally { setSaving(false) }
  }
  return <section className="space-y-4">
    <h2 className="font-semibold">{t('clientTemplates.title')}</h2>
    <p className="text-sm text-muted-foreground">{t('clientTemplates.hint')}</p>
    {loaded.error ? <div role="alert">{loaded.error}<Button variant="link" onClick={() => void loaded.refresh()}>{t('common.retry')}</Button></div>
      : loaded.loading && !loaded.data ? <p role="status">{t('common.loading')}</p>
      : <fieldset disabled={saving} className="min-w-0 space-y-4">
        {(['singBox', 'mihomo'] as const).map(format => <div key={format} className="space-y-2">
          <Label htmlFor={`${id}-${format}`}>{format === 'singBox' ? 'sing-box JSON' : 'Mihomo YAML'}</Label>
          <Textarea id={`${id}-${format}`} value={draft[format]} onChange={e => change(format, e.target.value)} rows={7} spellCheck={false} className="min-w-0 max-w-full [field-sizing:fixed] font-mono text-sm" />
          <Label htmlFor={`${id}-${format}-file`}>{t('clientTemplates.upload', { format: format === 'singBox' ? 'sing-box' : 'Mihomo' })}</Label>
          <FileField id={`${id}-${format}-file`} accept={format === 'singBox' ? '.json' : '.yaml,.yml'} onChange={e => { const file = e.target.files?.[0]; e.target.value = ''; void upload(format, file) }} />
        </div>)}
        <div className="flex flex-wrap gap-2"><Button type="button" disabled={!dirty} onClick={() => void save()}>{saving ? t('common.loading') : t('clientTemplates.save')}</Button>
          <Button type="button" variant="outline" disabled={!dirty} onClick={() => { dirtyRef.current = false; setDirty(false); setDraft(loaded.data?.subscriptionTemplates ?? {singBox:'',mihomo:''}); setError(''); setMessage('') }}>{t('clientTemplates.discard')}</Button></div>
      </fieldset>}
    {error && <p role="alert" className="break-words text-sm text-destructive">{error}</p>}
    {message && <p role="status" className="text-sm">{message}</p>}
  </section>
}
