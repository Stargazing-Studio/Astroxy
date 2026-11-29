'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { ValidatedForm } from '@/components/ui/validated-form'
import { Disclosure, DisclosureTitle } from '@/components/ui/disclosure'
import { useState } from 'react'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

export function EntrySubscription() {
  const { t } = useI18n()
  const [entry, setEntry] = useState('socks5://127.0.0.1:1080')
  const [key, setKey] = useState('')
  const [profile,setProfile]=useState('')
  const [format, setFormat] = useState('clash')
  const [link, setLink] = useState('')
  const [error, setError] = useState('')
  return <Disclosure className="rounded-2xl border border-border bg-card p-5">
    <DisclosureTitle className="cursor-pointer font-semibold">{t('entrySubscription.title')}</DisclosureTitle>
    <ValidatedForm className="mt-4 space-y-4" onSubmit={e => {
      e.preventDefault(); setError(''); setLink('')
      try {
        const url = new URL(entry)
        if (!['http:', 'https:', 'socks5:'].includes(url.protocol) || !url.port || url.username || url.password || url.search || url.hash || (url.pathname && url.pathname !== '/')) throw new Error('invalid')
        const result = new URL('/api/entry-sub', window.location.origin)
        result.search = new URLSearchParams({ entry, key, format,profile }).toString()
        setLink(result.toString())
      } catch { setError(t('entrySubscription.invalid')) }
    }}>
      <p className="max-w-3xl text-sm text-muted-foreground">{t('entrySubscription.hint')}</p>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="grid gap-1 text-sm">{t('clientSnippets.entry')}<Input required value={entry} onChange={e => { setEntry(e.target.value); setLink('') }} /></label>
        <label className="grid gap-1 text-sm">{t('entrySubscription.key')}<Input type="password" autoComplete="off" required value={key} onChange={e => { setKey(e.target.value); setLink('') }} /></label>
        <label className="grid gap-1 text-sm">{t('clients.profileOptional')}<Input value={profile} onChange={e=>{setProfile(e.target.value);setLink('')}} /></label>
        <label className="grid gap-1 text-sm">{t('grants.format')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" value={format} onValueChange={value => { setFormat(value); setLink('') }}>{['clash', 'mihomo', 'sing-box', 'v2ray', 'plain', 'surge', 'quantumult', 'loon'].map(f => <ChoiceOption value={f} key={f}>{f}</ChoiceOption>)}</ChoiceSelect></label>
      </div>
      <Button type="submit" disabled={!key.trim()}>{t('entrySubscription.generate')}</Button>
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      {link && <div className="space-y-2"><Input aria-label={t('entrySubscription.link')} readOnly value={link} onFocus={e => e.target.select()} className="font-mono" /><p className="text-sm text-muted-foreground">{t('entrySubscription.linkHint')}</p><Button type="button" variant="ghost" onClick={() => { setLink(''); setKey('') }}>{t('entrySubscription.clear')}</Button></div>}
    </ValidatedForm>
  </Disclosure>
}
