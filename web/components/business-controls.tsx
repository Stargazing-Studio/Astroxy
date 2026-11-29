'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { useRef, useState } from 'react'
import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { FeedbackReceipt, ProxySession, Settings } from '@/lib/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

export function BusinessControls({settings}: {settings: Partial<Pick<Settings, 'entryAPIKeys' | 'listenerProfiles'>>}) {
  const { t } = useI18n()
  const [profile, setProfile] = useState('')
  const [client, setClient] = useState('')
  const clients = profile ? settings.listenerProfiles?.find(p => (p.id??p.name) === profile)?.apiKeys : settings.entryAPIKeys
  return <section id="settings-business" className="scroll-mt-40 space-y-4 rounded-2xl border border-border bg-card p-5">
    <div><h2 className="text-lg font-semibold">{t('business.title')}</h2><p className="mt-1 max-w-3xl text-sm text-muted-foreground">{t('business.hint')}</p></div>
    <div className="grid gap-3 sm:grid-cols-2">
      <label className="grid gap-1 text-sm">{t('dryRun.profile')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" value={profile} onValueChange={value => { setProfile(value); setClient('') }}><ChoiceOption value="">{t('workspace.defaultListener')}</ChoiceOption>{settings.listenerProfiles?.map(p => <ChoiceOption key={p.id??p.name} value={p.id??p.name}>{p.name}</ChoiceOption>)}</ChoiceSelect></label>
      <label className="grid gap-1 text-sm">{t('dryRun.client')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" value={client} onValueChange={value => setClient(value)}><ChoiceOption value="">{t('business.choose')}</ChoiceOption>{clients?.filter(c => c.id).map(c => <ChoiceOption key={c.id} value={c.id!}>{c.name}</ChoiceOption>)}</ChoiceSelect></label>
    </div>
    {client && <ClientControls key={`${profile}:${client}`} client={client} profile={profile} />}
  </section>
}

type Pending = { kind: 'rotate'; session: ProxySession; key: string } | { kind: 'feedback'; receipt: FeedbackReceipt; seconds: number }

function ClientControls({ client, profile }: { client: string; profile: string }) {
  const { t } = useI18n()
  const sessions = useFetch(signal => api.business.sessions(client, profile, signal), [client, profile])
  const receipts = useFetch(signal => api.business.receipts(client, profile, signal), [client, profile])
  const [seconds, setSeconds] = useState('300')
  const [pending, setPending] = useState<Pending | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [success, setSuccess] = useState('')
  const writing = useRef(false)
  const refresh = () => { void sessions.refresh(); void receipts.refresh() }
  const validSeconds = Number.isInteger(Number(seconds)) && Number(seconds) >= 1 && Number(seconds) <= 3600
  async function confirm() {
    if (!pending || writing.current) return
    writing.current = true; setBusy(true); setError(''); setSuccess('')
    try {
      if (pending.kind === 'rotate') {
        await api.business.rotate(client, profile, pending.session.id, pending.session.generation, pending.key)
      } else {
        const r = pending.receipt
        await api.business.feedback(client, profile, { receipt: r.id, nodeId: r.nodeId, target: r.target, cooldownSeconds: pending.seconds })
      }
      setSuccess(t(pending.kind === 'rotate' ? 'business.rotated' : 'business.cooled'))
      setPending(null); refresh()
    } catch (err) { setError(err instanceof Error ? err.message : t('selections.failed')) }
    finally { writing.current = false; setBusy(false) }
  }
  return <div className="space-y-5">
    <Button variant="outline" disabled={busy} onClick={refresh}>{t('common.refresh')}</Button>
    {success && <p role="status" className="text-sm">{success}</p>}
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
    {pending && <div className="space-y-3 border-y border-border py-4">
      <p className="break-words text-sm">{pending.kind === 'rotate' ? t('business.confirmRotate', { exit: pending.session.exitIp }) : t('business.confirmFeedback', { node: pending.receipt.nodeId, target: pending.receipt.target, seconds: pending.seconds })}</p>
      <div className="flex gap-2"><Button disabled={busy} onClick={() => void confirm()}>{t(busy ? 'common.loading' : 'common.confirm')}</Button><Button disabled={busy} variant="ghost" onClick={() => { setPending(null); setError('') }}>{t('common.cancel')}</Button></div>
    </div>}
    <div className="space-y-2"><h3 className="font-medium">{t('business.sessions')}</h3>
      {sessions.loading && <p role="status">{t('common.loading')}</p>}
      {sessions.error && <p role="alert" className="text-sm text-destructive">{sessions.error}</p>}
      {!sessions.loading && !sessions.error && !sessions.data?.items.length && <p className="text-sm text-muted-foreground">{t('business.noSessions')}</p>}
      {sessions.data?.items.map(row => <div key={row.id} className="flex flex-wrap items-center justify-between gap-3 border-b border-border py-3">
        <div className="min-w-0 text-sm"><p>{row.session || t('business.defaultSession')} · {row.country || 'Any'}</p><p className="break-all font-mono">{row.exitIp || t('common.unknown')} · {row.nodeId}</p><p className="text-muted-foreground">{t('business.expires')} {new Date(row.expiresAt).toLocaleString()}</p></div>
        <Button variant="outline" disabled={busy || !!pending || !row.exitIp} onClick={() => { setError(''); setPending({ kind: 'rotate', session: row, key: Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('') }) }}>{t('business.rotate')}</Button>
      </div>)}
    </div>
    <div className="space-y-2"><h3 className="font-medium">{t('business.feedback')}</h3><p className="text-sm text-muted-foreground">{t('business.receiptHint')}</p>
      <label className="grid max-w-xs gap-1 text-sm">{t('business.seconds')}<Input type="number" min={1} max={3600} step={1} value={seconds} disabled={busy || !!pending} onChange={e => setSeconds(e.target.value)} /></label>
      {receipts.loading && <p role="status">{t('common.loading')}</p>}
      {receipts.error && <p role="alert" className="text-sm text-destructive">{receipts.error}</p>}
      {!receipts.loading && !receipts.error && !receipts.data?.items.length && <p className="text-sm text-muted-foreground">{t('business.noReceipts')}</p>}
      {receipts.data?.items.map(row => <div key={row.id} className="flex flex-wrap items-center justify-between gap-3 border-b border-border py-3"><div className="min-w-0 break-all text-sm"><p className="font-mono">{row.target}</p><p className="text-muted-foreground">{row.nodeId}</p></div><Button variant="outline" disabled={busy || !!pending || !validSeconds} onClick={() => { setError(''); setPending({ kind: 'feedback', receipt: row, seconds: Number(seconds) }) }}>{t('business.cool')}</Button></div>)}
    </div>
  </div>
}
