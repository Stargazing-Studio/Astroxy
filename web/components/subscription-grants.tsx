'use client'

import { DateField } from '@/components/ui/date-field'
import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { ValidatedForm } from '@/components/ui/validated-form'
import { useState } from 'react'
import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { SubscriptionGrant, SubscriptionAudit } from '@/lib/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { SelectionSelect } from '@/components/selection-select'
import { NameTemplateField } from '@/components/name-template-field'
import { useUnsavedChanges } from '@/lib/navigation-guard'

const empty = () => ({ name: '', format: 'clash', groupId: '', clientId: '', limit: 100, updateHours: 1, expiresAt: '', nameTemplate: '' })

export function SubscriptionGrants() {
  const { t, locale } = useI18n()
  const grants = useFetch(signal => api.grants.list(signal), [])
  const [profile, setProfile] = useState('')
  const config = useFetch(signal => api.config.get(signal), [])
  const clients = useFetch(signal => api.clients.list(signal, profile), [profile])
  const [draft, setDraft] = useState<ReturnType<typeof empty> | null>(null)
  const [link, setLink] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [action, setAction] = useState<{ grant: SubscriptionGrant; kind: 'rotate' | 'revoke' } | null>(null)
  const [grace, setGrace] = useState('0')
  const [audit, setAudit] = useState<{ name: string; rows: SubscriptionAudit[] } | null>(null)
  useUnsavedChanges(!!draft || link !== '')
  const reveal = (path: string) => setLink(new URL(path, window.location.origin).href)
  const perform = async () => {
    if (!action || busy) return
    setBusy(true); setError('')
    try {
      if (action.kind === 'rotate') { const result = await api.grants.rotate(action.grant.id, action.grant.version, Number(grace)); reveal(result.path) }
      else await api.grants.revoke(action.grant.id, action.grant.version)
      setAction(null); await grants.refresh()
    } catch (err) { setError(err instanceof Error ? err.message : t('selections.failed')) }
    finally { setBusy(false) }
  }
  return <section className="space-y-4">
    <div className="flex flex-wrap items-center justify-between gap-3"><div><h2 className="text-lg font-semibold">{t('grants.title')}</h2><p className="mt-1 max-w-3xl text-sm text-muted-foreground">{t('grants.hint')}</p></div><Button disabled={busy || !!draft} onClick={() => { setDraft(empty()); setLink(''); setError('') }}>{t('grants.create')}</Button></div>
    {link && <div className="space-y-2 rounded-md bg-muted p-4"><p className="text-sm font-medium">{t('grants.once')}</p><Input readOnly value={link} aria-label={t('grants.link')} onFocus={e => e.target.select()} /><div className="flex gap-2"><Button variant="outline" onClick={async () => { try { await navigator.clipboard.writeText(link) } catch { setError(t('grants.manualCopy')) } }}>{t('common.copy')}</Button><Button variant="ghost" onClick={() => setLink('')}>{t('common.close')}</Button></div></div>}
    {grants.loading && <p role="status">{t('common.loading')}</p>}
    {grants.error && <p role="alert" className="text-sm text-destructive">{grants.error} <Button onClick={grants.refresh}>{t('common.retry')}</Button></p>}
    {!grants.loading && !grants.error && !grants.data?.items.length && <p className="text-sm text-muted-foreground">{t('grants.empty')}</p>}
    <ul className="divide-y divide-border">{grants.data?.items.map(g => <li key={g.id} className="flex flex-wrap items-center justify-between gap-3 py-3">
      <div><p className="text-sm font-medium">{g.name}</p><p className="text-xs text-muted-foreground">{g.format} · {g.limit} · {g.disabled ? t('grants.revoked') : g.expiresAt ? new Date(g.expiresAt).toLocaleString(locale) : t('grants.noExpiry')}</p></div>
      <div className="flex flex-wrap gap-2"><Button size="sm" variant="outline" disabled={busy} onClick={async () => { setBusy(true); setError(''); try { const result = await api.grants.audit(g.id); setAudit({ name: g.name, rows: [...result.items].reverse() }) } catch (err) { setError(err instanceof Error ? err.message : t('selections.failed')) } finally { setBusy(false) } }}>{t('grants.audit')}</Button><Button size="sm" variant="outline" disabled={busy || g.disabled} onClick={() => { setAction({ grant: g, kind: 'rotate' }); setGrace('0') }}>{t('grants.rotate')}</Button><Button size="sm" variant="outline" disabled={busy || g.disabled} onClick={() => setAction({ grant: g, kind: 'revoke' })}>{t('grants.revoke')}</Button></div>
    </li>)}</ul>
    {action && <div className="space-y-3 rounded-md border border-border p-4"><p className="text-sm">{t(action.kind === 'rotate' ? 'grants.rotateHint' : 'grants.revokeHint', { name: action.grant.name })}</p>{action.kind === 'rotate' && <label className="grid gap-1 text-sm">{t('grants.grace')}<Input type="number" min={0} max={3600} step={1} value={grace} onChange={e => setGrace(e.target.value)} /></label>}<div className="flex gap-2"><Button disabled={busy || !/^\d+$/.test(grace) || Number(grace) > 3600} onClick={() => void perform()}>{t('common.confirm')}</Button><Button variant="ghost" disabled={busy} onClick={() => setAction(null)}>{t('common.cancel')}</Button></div></div>}
    {draft && <ValidatedForm className="space-y-4 border-t border-border pt-4" onSubmit={async e => { e.preventDefault(); if (busy) return; setBusy(true); setError(''); try { const result = await api.grants.create({ ...draft, spec: { version: 1 }, expiresAt: draft.expiresAt ? new Date(draft.expiresAt).toISOString() : null }); reveal(result.path); setDraft(null); await grants.refresh() } catch (err) { setError(err instanceof Error ? err.message : t('selections.failed')) } finally { setBusy(false) } }}><fieldset disabled={busy} className="space-y-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <label className="grid gap-1.5 text-sm">{t('grants.name')}<Input required maxLength={80} value={draft.name} onChange={e => setDraft({ ...draft, name: e.target.value })} /></label>
        <label className="grid gap-1.5 text-sm">{t('grants.format')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" value={draft.format} onValueChange={value => setDraft({ ...draft, format: value })}>{['clash', 'mihomo', 'sing-box', 'v2ray', 'plain', 'surge', 'quantumult', 'loon'].map(f => <ChoiceOption value={f} key={f}>{f}</ChoiceOption>)}</ChoiceSelect></label>
        <label className="grid gap-1.5 text-sm">{t('grants.limit')}<Input required type="number" min={1} max={10000} step={1} value={draft.limit} onChange={e => setDraft({ ...draft, limit: Number(e.target.value) })} /></label>
        <label className="grid gap-1.5 text-sm">{t('grants.interval')}<Input required type="number" min={1} max={168} step={1} value={draft.updateHours} onChange={e => setDraft({ ...draft, updateHours: Number(e.target.value) })} /></label>
        <label className="grid gap-1.5 text-sm">{t('grants.expiry')}<DateField withTime value={draft.expiresAt} onValueChange={value => setDraft({ ...draft, expiresAt: value })} /></label>
        <label className="grid gap-1.5 text-sm">{t('dryRun.profile')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" value={profile} disabled={config.loading || !!config.error} onValueChange={value => { setProfile(value); setDraft({ ...draft, clientId: '' }) }}><ChoiceOption value="">{t('workspace.defaultListener')}</ChoiceOption>{config.data?.listenerProfiles?.map(p => <ChoiceOption key={p.id ?? p.name} value={p.id ?? p.name}>{p.name}</ChoiceOption>)}</ChoiceSelect></label>
        <label className="grid gap-1.5 text-sm">{t('grants.client')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" value={draft.clientId} onValueChange={value => setDraft({ ...draft, clientId: value })} disabled={clients.loading || !!clients.error}><ChoiceOption value="">{t('grants.independent')}</ChoiceOption>{clients.data?.items.filter(k => k.id).map(k => <ChoiceOption key={k.id} value={k.id}>{k.name}</ChoiceOption>)}</ChoiceSelect></label>
      </div>
      {config.error && <p role="alert" className="text-sm text-destructive">{config.error} <Button type="button" onClick={config.refresh}>{t('common.retry')}</Button></p>}
      {clients.error && <p role="alert" className="text-sm text-destructive">{clients.error} <Button type="button" onClick={clients.refresh}>{t('common.retry')}</Button></p>}
      <SelectionSelect value={draft.groupId} groupsOnly onChange={groupId => setDraft({ ...draft, groupId })} />
      <p className="text-xs text-muted-foreground">{t('grants.allHint')}</p>
      <NameTemplateField value={draft.nameTemplate} onChange={nameTemplate => setDraft({ ...draft, nameTemplate })} />
    </fieldset><div className="flex gap-2"><Button type="submit" disabled={busy}>{t('grants.generate')}</Button><Button type="button" variant="ghost" disabled={busy} onClick={() => setDraft(null)}>{t('common.cancel')}</Button></div></ValidatedForm>}
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
    {audit && <div className="space-y-2 border-t border-border pt-4"><div className="flex items-center justify-between gap-2"><h3 className="text-sm font-medium">{audit.name} · {t('grants.audit')}</h3><Button size="sm" variant="ghost" onClick={() => setAudit(null)}>{t('common.close')}</Button></div>{!audit.rows.length && <p className="text-sm text-muted-foreground">{t('grants.noAudit')}</p>}<div className="max-h-80 overflow-auto"><table className="w-full text-left text-sm"><thead><tr>{['at', 'ip', 'agent', 'nodes', 'status'].map(key => <th key={key} className="px-3 py-2">{t(`grants.${key}`)}</th>)}</tr></thead><tbody>{audit.rows.map((row, i) => <tr key={`${row.at}:${i}`} className="border-t border-border"><td className="whitespace-nowrap px-3 py-2">{new Date(row.at).toLocaleString(locale)}</td><td className="px-3 py-2 font-mono">{row.ip}</td><td className="max-w-64 break-words px-3 py-2">{row.userAgent}</td><td className="px-3 py-2">{row.nodes}</td><td className="px-3 py-2">{row.status}</td></tr>)}</tbody></table></div></div>}
  </section>
}
