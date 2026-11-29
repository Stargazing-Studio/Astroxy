'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { ValidatedForm } from '@/components/ui/validated-form'
import { useState } from 'react'
import { api } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { DryRunResult, Settings } from '@/lib/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

export function RouteDryRun({ settings }: {settings: Partial<Pick<Settings, 'entryAPIKeys' | 'listenerProfiles'>>}) {
  const { t } = useI18n()
  const [target, setTarget] = useState('')
  const [profile, setProfile] = useState('')
  const [clientId, setClientId] = useState('')
  const [username, setUsername] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [result, setResult] = useState<DryRunResult | null>(null)
  const clients = profile ? settings.listenerProfiles?.find(p => (p.id??p.name) === profile)?.apiKeys : settings.entryAPIKeys
  return <section id="settings-dryrun" className="scroll-mt-40 space-y-4 rounded-2xl border border-border bg-card p-5">
    <div><h2 className="text-lg font-semibold">{t('dryRun.title')}</h2><p className="mt-1 text-sm text-muted-foreground">{t('dryRun.hint')}</p></div>
    <ValidatedForm className="space-y-3" onSubmit={async e => { e.preventDefault(); if (busy) return; setBusy(true); setError(''); setResult(null); try { setResult(await api.connections.dryRun({ target, profile, clientId, username })) } catch (err) { setError(err instanceof Error ? err.message : t('selections.failed')) } finally { setBusy(false) } }}>
      <fieldset disabled={busy} className="grid gap-3 sm:grid-cols-2">
        <label className="grid gap-1 text-sm">{t('dryRun.target')}<Input required value={target} placeholder="api.github.com:443" onChange={e => { setTarget(e.target.value); setResult(null) }} /></label>
        <label className="grid gap-1 text-sm">{t('dryRun.profile')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" value={profile} onValueChange={value => { setProfile(value); setClientId(''); setResult(null) }}><ChoiceOption value="">{t('workspace.defaultListener')}</ChoiceOption>{settings.listenerProfiles?.map(p => <ChoiceOption key={p.id??p.name} value={p.id??p.name}>{p.name}</ChoiceOption>)}</ChoiceSelect></label>
        <label className="grid gap-1 text-sm">{t('dryRun.client')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" value={clientId} onValueChange={value => { setClientId(value); setResult(null) }}><ChoiceOption value="">{t('dryRun.noClient')}</ChoiceOption>{clients?.filter(c => c.id).map(c => <ChoiceOption key={c.id} value={c.id!}>{c.name}</ChoiceOption>)}</ChoiceSelect></label>
        <label className="grid gap-1 text-sm">{t('dryRun.username')}<Input value={username} placeholder="astroxy;cc=JP;session=task01" onChange={e => { setUsername(e.target.value); setResult(null) }} /></label>
      </fieldset>
      <Button disabled={busy || !target.trim()} type="submit">{t(busy ? 'common.loading' : 'dryRun.run')}</Button>
    </ValidatedForm>
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
    {result && <div role="status" className="space-y-3 border-t border-border pt-4 text-sm"><dl className="grid gap-3 sm:grid-cols-2"><div><dt className="text-muted-foreground">{t('connections.rule')}</dt><dd>{result.rule || t('dryRun.fallback')} → {result.action}</dd></div><div><dt className="text-muted-foreground">{t('dryRun.candidates')}</dt><dd>{result.candidates} · {result.strategy}</dd></div><div><dt className="text-muted-foreground">{t('dryRun.selected')}</dt><dd>{result.nodeName || '—'} {result.exitIp}</dd></div><div><dt className="text-muted-foreground">{t('dryRun.lease')}</dt><dd>{t(result.leaseHit ? 'common.yes' : 'common.no')}</dd></div></dl><ol className="flex flex-wrap gap-3">{result.stages?.map(stage=><li key={stage.name}>{t(`dryRun.stages.${stage.name}`)}: {stage.remaining}</li>)}</ol><ul className="space-y-1">{result.reasons.map(reason => <li key={reason}>{t(`dryRun.reasons.${reason}`)}</li>)}</ul></div>}
  </section>
}
