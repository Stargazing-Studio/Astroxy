'use client'

import { Checkbox } from '@/components/ui/checkbox'
import { ValidatedForm } from '@/components/ui/validated-form'
import { useAuth } from '@/lib/auth-context'
import { Input } from '@/components/ui/input'
import { useState } from 'react'
import { ProxyNode } from '@/lib/types'
import { api } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'
import { AssetFields } from '@/components/asset-fields'

export function NodeMetadataEditor({ node, onSaved }: { node: ProxyNode; onSaved: () => void }) {
  const { t } = useI18n()
 const { role }=useAuth()
 const [allowed,setAllowed]=useState(node.allowedClientIds?.join(",") ?? "")
  const [pinned, setPinned] = useState(node.pinned ?? false)
  const [retained, setRetained] = useState(node.retained ?? false)
  const [asset, setAsset] = useState(node.asset ?? {})
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  return <ValidatedForm className="mb-6 space-y-4 border-b border-border pb-6" onSubmit={async e => {
    e.preventDefault(); if (busy) return; setBusy(true); setError('')
    try { await api.nodes.update(node.id, { pinned, retained, asset, ...(role === "admin" ? {allowedClientIds: allowed.split(",").map(s=>s.trim()).filter(Boolean)} : {}) }); onSaved() }
    catch (err) { setError(err instanceof Error ? err.message : t('assets.saveFailed')) }
    finally { setBusy(false) }
  }}>
    <fieldset disabled={busy} className="space-y-3">
      <label className="flex items-center gap-2 text-sm"><Checkbox  checked={pinned} onCheckedChange={checked => setPinned((checked === true))} />{t('assets.pin')}</label>
      <label className="flex items-center gap-2 text-sm"><Checkbox  checked={retained} onCheckedChange={checked => setRetained((checked === true))} />{t('assets.retain')}</label>
      <p className="text-xs text-muted-foreground">{t('assets.retainHint')}</p>
      {role === 'admin' && <label className="grid gap-1 text-sm">{t('clients.exclusive')}<Input value={allowed} onChange={e=>setAllowed(e.target.value)} /><span className="text-sm text-muted-foreground">{t('clients.exclusiveHint')}</span></label>}
      <AssetFields value={asset} onChange={setAsset} />
    </fieldset>
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
    <Button type="submit" disabled={busy}>{t(busy ? 'assets.saving' : 'assets.save')}</Button>
  </ValidatedForm>
}
