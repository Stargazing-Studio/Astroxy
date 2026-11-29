'use client'

import { useEffect, useRef, useState } from 'react'
import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import type { ProxyNode } from '@/lib/types'

export function RelayEditor({ node, onSaved }: { node: ProxyNode; onSaved: () => void }) {
  const { t } = useI18n()
  const [search, setSearch] = useState('')
  const [chosen, setChosen] = useState<ProxyNode[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
	const mounted = useRef(false)
	useEffect(() => { mounted.current = true; return () => { mounted.current = false } }, [])
  const nodes = useFetch(signal => api.nodes.list({ search, size: 20 }, signal), [search])
  const save = async (ids: string[]) => {
    if (busy) return
    setBusy(true); setError('')
    try { await api.nodes.update(node.id, { relayIds: ids }); if (mounted.current) onSaved() } catch (e) { if (mounted.current) setError(e instanceof Error ? e.message : t('relay.failed')) } finally { if (mounted.current) setBusy(false) }
  }
  return <section className="mb-6 space-y-3 border-b pb-6">
    <h3 className="font-semibold">{t('relay.title')}</h3>
    <p className="text-sm text-muted-foreground">{t('relay.hint')}</p>
    {node.relayPath?.length ? <div className="text-sm"><p>{node.relayPath.join(' → ')} → {node.name}</p><Button type="button" variant="outline" disabled={busy} onClick={() => void save([])}>{t('relay.remove')}</Button></div> : null}
    <Input aria-label={t('relay.search')} placeholder={t('relay.search')} value={search} onChange={e => setSearch(e.target.value)} disabled={busy} />
	{nodes.loading && <p role="status" className="text-sm text-muted-foreground">{t('common.loading')}</p>}
    {chosen.map((p, i) => <div key={p.id} className="flex items-center justify-between gap-2 text-sm"><span>{i + 1}. {p.name}</span><Button type="button" variant="ghost" disabled={busy} onClick={() => setChosen(chosen.filter(x => x.id !== p.id))}>{t('probeScope.remove')}</Button></div>)}
    {nodes.error ? <p role="alert" className="text-sm text-destructive">{nodes.error}<Button type="button" variant="link" onClick={() => void nodes.refresh()}>{t('common.retry')}</Button></p> : <div className="max-h-48 space-y-1 overflow-y-auto">{nodes.data?.items.filter(p => p.id !== node.id && !p.relayPath?.length && !chosen.some(x => x.id === p.id)).map(p => <Button key={p.id} type="button" variant="ghost" className="h-auto w-full justify-start whitespace-normal text-left" disabled={busy || chosen.length >= 2} onClick={() => setChosen([...chosen, p])}>{p.name} · {p.protocol}</Button>)}</div>}
    <Button type="button" disabled={busy || chosen.length === 0} onClick={() => void save(chosen.map(p => p.id))}>{busy ? t('common.loading') : t('relay.save')}</Button>
    {error && <p role="alert" className="break-words text-sm text-destructive">{error}</p>}
  </section>
}
