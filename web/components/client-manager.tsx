'use client'

import { Checkbox } from '@/components/ui/checkbox'
import { Textarea } from '@/components/ui/textarea'
import { DateField } from '@/components/ui/date-field'
import { ValidatedForm } from '@/components/ui/validated-form'
import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { useRef, useState } from 'react'
import { api } from '@/lib/api'
import { useUnsavedChanges } from '@/lib/navigation-guard'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { ClientPolicy, ManagedClient, ListenerProfile } from '@/lib/types'
import { formatBytesI18n } from '@/lib/format-i18n'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { SelectionSelect } from '@/components/selection-select'

const defaultPolicy: ClientPolicy = { disabled: false, selection: { version: 1 }, maxConnections: 0, maxNetworkConnections: 0, periodDays: 0, bytesPerSecond: 0 }

type ManagerProps={onChanged?: ()=>void | Promise<void>; profiles?: ListenerProfile[]}
export function ClientManager(props: ManagerProps) {
 const [profile,setProfile]=useState('')
 return <ClientPanel key={profile} {...props} profile={profile} setProfile={setProfile}/>
}
function ClientPanel({onChanged, profiles=[],profile,setProfile}:ManagerProps & {profile:string;setProfile:(value:string)=>void}) {
  const { t } = useI18n()
  const clients = useFetch(signal => api.clients.list(signal,profile), [profile])
  const [editing, setEditing] = useState<ManagedClient | 'new' | null>(null)
  const [secret, setSecret] = useState('')
  const [rotate, setRotate] = useState<ManagedClient | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useUnsavedChanges(editing !== null || rotate !== null || secret !== '')
  return <section id="settings-clients" className="scroll-mt-40 space-y-4 rounded-2xl border border-border bg-card p-5">
    <div className="flex flex-wrap items-center justify-between gap-3"><div><h2 className="text-lg font-semibold">{t('clients.title')}</h2><p className="mt-1 max-w-3xl text-sm text-muted-foreground">{t('clients.hint')}</p></div><Button disabled={!!editing || busy} onClick={() => { setSecret(''); setEditing('new') }}>{t('clients.add')}</Button></div>
    <label className="grid max-w-sm gap-1 text-sm">{t('dryRun.profile')}<ChoiceSelect disabled={busy || !!editing || !!rotate} value={profile} onValueChange={value => setProfile(value)} className="h-10 rounded-md border border-input bg-background px-3"><ChoiceOption value="">{t('workspace.defaultListener')}</ChoiceOption>{profiles.map(p=><ChoiceOption key={p.id??p.name} value={p.id??p.name}>{p.name}</ChoiceOption>)}</ChoiceSelect></label>
    {clients.loading && <p role="status">{t('common.loading')}</p>}
    {(clients.error || error) && <p role="alert" className="text-sm text-destructive">{clients.error || error} <Button variant="ghost" onClick={clients.refresh}>{t('common.retry')}</Button></p>}
    {secret && <div className="space-y-2 border-y border-border py-3"><p className="text-sm font-medium">{t('clients.saveKey')}</p><Input aria-label={t('clients.newKey')} readOnly value={secret} className="font-mono" onFocus={e => e.target.select()} /><Button variant="ghost" onClick={() => setSecret('')}>{t('clients.hideKey')}</Button></div>}
    {editing && <ClientEditor profile={profile} key={editing === 'new' ? 'new' : editing.id} client={editing === 'new' ? undefined : editing} close={() => setEditing(null)} saved={key => { setSecret(key); setEditing(null); void clients.refresh(); void onChanged?.() }} />}
    {rotate && <div className="space-y-3 border-y border-border py-3"><p className="text-sm">{t('clients.rotateConfirm', { name: rotate.name })}</p><div className="flex gap-2"><Button disabled={busy} onClick={async () => { setBusy(true); setError(''); try { const result = await api.clients.rotate(rotate.id,profile); setSecret(result.key); setRotate(null); void clients.refresh(); void onChanged?.() } catch (err) { setError(err instanceof Error ? err.message : t('selections.failed')) } finally { setBusy(false) } }}>{t('common.confirm')}</Button><Button disabled={busy} variant="ghost" onClick={() => setRotate(null)}>{t('common.cancel')}</Button></div></div>}
    {!clients.loading && !clients.error && !clients.data?.items.length && <p className="text-sm text-muted-foreground">{t('clients.empty')}</p>}
    <div className="divide-y divide-border">{clients.data?.items.map(client => <div key={client.id} className="space-y-2 py-4"><div className="flex flex-wrap items-center justify-between gap-3"><div className="min-w-0 text-sm"><p className="font-medium">{client.name} · {t(client.policy?.disabled ? 'clients.disabled' : 'clients.enabled')}</p><p className="break-all font-mono text-muted-foreground">{client.fingerprint} · {client.id}</p>{client.legacy && <p className="text-muted-foreground">{t('clients.legacy')}</p>}</div><div className="flex gap-2"><Button variant="outline" disabled={!!editing || busy} onClick={() => { setSecret(''); setEditing(client) }}>{t('common.edit')}</Button><Button variant="outline" disabled={busy || !!rotate} onClick={() => { setSecret(''); setRotate(client) }}>{t('clients.rotateKey')}</Button></div></div><ClientUsage profile={profile} id={client.id} /></div>)}</div>
  </section>
}

function ClientUsage({ id,profile }: { id: string;profile:string }) {
  const { t, locale } = useI18n()
  const [open, setOpen] = useState(false)
  const usage = useFetch(signal => open ? api.clients.usage(id, signal,profile) : Promise.resolve(null), [id, open,profile])
  return <div className="text-sm"><Button variant="ghost" size="sm" onClick={() => setOpen(!open)}>{t('clients.usage')}</Button>{open && <div className="space-y-1 pl-3">{usage.loading && <p>{t('common.loading')}</p>}{usage.error && <p role="alert">{usage.error} <Button variant="ghost" onClick={usage.refresh}>{t('common.retry')}</Button></p>}{usage.data && <><p>{t('clients.usageValues', { up: formatBytesI18n(usage.data.upload, locale), down: formatBytesI18n(usage.data.download, locale), reserved: formatBytesI18n(usage.data.reserved, locale) })}</p><p className="text-muted-foreground">{t('clients.reservedHint')}</p><Button variant="ghost" size="sm" onClick={usage.refresh}>{t('common.refresh')}</Button></>}</div>}</div>
}

function ClientEditor({ client, close, saved,profile }: { profile:string;client?: ManagedClient; close: () => void; saved: (key: string) => void }) {
  const { t } = useI18n()
  const [name, setName] = useState(client?.name ?? '')
  const [policy, setPolicy] = useState<ClientPolicy>(client?.policy ?? defaultPolicy)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const guard = useRef(false)
  const patch = (next: Partial<ClientPolicy>) => setPolicy(current => ({ ...current, ...next }))
  return <ValidatedForm className="space-y-4 border-y border-border py-4" onSubmit={async e => {
    e.preventDefault(); if (guard.current) return; guard.current = true; setBusy(true); setError('')
    try { const result = client ? await api.clients.update(client.id, { name, policy },profile) : await (profile ? api.clients.create({ name, policy },profile) : api.clients.create({ name, policy })); saved(result.key) }
    catch (err) { setError(err instanceof Error ? err.message : t('selections.failed')) }
    finally { guard.current = false; setBusy(false) }
  }}>
    <fieldset disabled={busy} className="min-w-0 space-y-4">
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="grid gap-1 text-sm">{t('clients.name')}<Input value={name} required maxLength={128} onChange={e => setName(e.target.value)} /></label>
        <label className="grid gap-1 text-sm">{t('clients.expiry')}<DateField withTime value={policy.expiresAt?.slice(0, 16) ?? ''} onValueChange={value => patch({ expiresAt: value ? `${value}:00Z` : undefined })} /></label>
        <label className="grid gap-1 text-sm">{t('clients.countries')}<Input value={policy.selection.countries?.join(',') ?? ''} placeholder="US,JP" onChange={e => patch({ selection: { ...policy.selection, countries: e.target.value.toUpperCase().split(',').filter(Boolean) } })} /></label>
        <SelectionSelect groupsOnly value={policy.groupId ?? ''} onChange={groupId => patch({ groupId })} />
        {(['maxConnections', 'maxNetworkConnections', 'bytesPerSecond', 'periodDays'] as const).map(field => <label key={field} className="grid gap-1 text-sm">{t(`clients.${field}`)}<Input type="number" min={0} step={1} max={field === 'periodDays' ? 366 : undefined} value={policy[field]} onChange={e => patch({ [field]: Number(e.target.value) })} /></label>)}
        <label className="grid gap-1 text-sm">{t('clients.quota')}<Input type="number" min={0} step={1} max={Number.MAX_SAFE_INTEGER} placeholder={t('clients.unlimited')} value={policy.quotaBytes ?? ''} onChange={e => patch({ quotaBytes: e.target.value === '' ? undefined : Number(e.target.value), periodStart: policy.periodStart || new Date().toISOString() })} /></label>
        <label className="grid gap-1 text-sm">{t('clients.periodStart')}<DateField withTime required={policy.quotaBytes != null || policy.periodDays > 0} value={policy.periodStart?.slice(0, 16) ?? ''} onValueChange={value => patch({ periodStart: value ? `${value}:00Z` : undefined })} /></label>
      </div>
      <label className="grid gap-1 text-sm">{t('clients.blocked')}<Textarea value={policy.blockedDomains?.join('\n') ?? ''} onChange={e => patch({ blockedDomains: e.target.value.split('\n').map(s => s.trim()).filter(Boolean) })} rows={3} className="min-w-0 max-w-full [field-sizing:fixed] rounded-md border border-input bg-background px-3 py-2" placeholder={'a.example\n*.blocked.example'} /></label>
      <label className="flex items-center gap-2 text-sm"><Checkbox  checked={policy.disabled} onCheckedChange={checked => patch({ disabled: (checked === true) })} />{t('clients.disabled')}</label>
      <fieldset className="flex flex-wrap gap-4"><legend className="mb-2 text-sm">{t('clients.operations')}</legend>{['entry', 'distribute', 'feedback', 'sessions'].map(op => <label key={op} className="flex items-center gap-2 text-sm"><Checkbox  checked={!policy.operations || policy.operations.includes(op)} onCheckedChange={checked => { const current = policy.operations ?? ['entry', 'distribute', 'feedback', 'sessions']; patch({ operations: (checked === true) ? [...current, op] : current.filter(item => item !== op) }) }} />{t(`clients.op.${op}`)}</label>)}</fieldset>
    </fieldset>
    <p className="max-w-3xl text-sm text-muted-foreground">{t('clients.saveHint')}</p>
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
    <div className="flex gap-2"><Button type="submit" disabled={busy || !name.trim()}>{t(busy ? 'common.loading' : 'common.save')}</Button><Button variant="ghost" disabled={busy} onClick={close}>{t('common.cancel')}</Button></div>
  </ValidatedForm>
}
