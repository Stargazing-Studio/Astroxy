'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { Disclosure, DisclosureTitle } from '@/components/ui/disclosure'
import { useId, useRef, useState } from 'react'
import { useFetch } from '@/hooks/use-fetch'
import { api } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

export function PACBuilder({ token, base }: { token: string; base: string }) {
  const { t } = useI18n()
  const id = useId()
  const [host, setHost] = useState('')
  const [profile, setProfile] = useState('')
  const [message, setMessage] = useState('')
  const [busy, setBusy] = useState(false)
  const linkRef = useRef<HTMLInputElement>(null)
  const health = useFetch(() => api.system.health(), [], { skipInitial: true })
  const query = new URLSearchParams({ token, host, ...(profile ? { profile } : {}) })
  const link = `${base}/pac?${query}`
  const available = !!health.data && !health.error && (profile ? health.data.listener?.profiles?.some(p => p.name === profile) : health.data.listener?.http)
  const ready = !!token && !!host && available && !busy
  const copy = async () => { try { await navigator.clipboard.writeText(link); setMessage(t('pac.copied')) } catch { linkRef.current?.focus(); linkRef.current?.select(); setMessage(t('pac.manualCopy')) } }
  const download = async () => {
    if (!ready) return
    setBusy(true); setMessage('')
    try { const text = await api.sub.pac({ token, host, profile: profile || undefined }); const url = URL.createObjectURL(new Blob([text], { type: 'application/x-ns-proxy-autoconfig' })); const anchor = document.createElement('a'); anchor.href = url; anchor.download = 'astroxy.pac'; anchor.click(); URL.revokeObjectURL(url) } catch (e) { setMessage(e instanceof Error ? e.message : t('pac.failed')) } finally { setBusy(false) }
  }
  return <Disclosure className="rounded-2xl border bg-card p-5" onToggle={e => { if (e.currentTarget.open && !health.data && !health.loading) void health.refresh() }}>
    <DisclosureTitle className="cursor-pointer font-semibold">{t('pac.title')}</DisclosureTitle>
    <div className="mt-4 space-y-4">
      <p className="text-sm text-muted-foreground">{t('pac.hint')}</p>
      <div className="grid gap-3 sm:grid-cols-2"><div className="space-y-1"><label htmlFor={`${id}-host`} className="text-sm font-medium">{t('pac.host')}</label><Input id={`${id}-host`} value={host} onChange={e => setHost(e.target.value)} placeholder="proxy.example.com" maxLength={253} /></div><div className="space-y-1"><label htmlFor={`${id}-profile`} className="text-sm font-medium">{t('pac.listener')}</label><ChoiceSelect id={`${id}-profile`} value={profile} onValueChange={value => setProfile(value)} className="h-10 w-full rounded-md border bg-background px-3 text-sm"><ChoiceOption value="" disabled={!health.data?.listener?.http}>{t('pac.default')}</ChoiceOption>{health.data?.listener?.profiles?.map(p => <ChoiceOption key={p.name} value={p.name}>{p.name} · {p.ports[0]}</ChoiceOption>)}</ChoiceSelect></div></div>
      {!health.loading && (health.data || health.error) && !available && <p className="text-sm text-muted-foreground">{health.error || t('pac.unavailable')} <Button type="button" variant="link" onClick={() => void health.refresh()}>{t('common.retry')}</Button></p>}
      {token && host && available && <Input ref={linkRef} readOnly aria-label={t('pac.link')} value={link} />}
      <div className="flex flex-wrap gap-2"><Button type="button" variant="outline" disabled={!ready} onClick={() => void copy()}>{t('common.copy')}</Button><Button type="button" disabled={!ready} onClick={() => void download()}>{busy ? t('common.loading') : t('common.download')}</Button></div>
      {message && <p role="status" className="break-words text-sm">{message}</p>}
    </div>
  </Disclosure>
}
