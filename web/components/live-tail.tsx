'use client'

import { useEffect, useRef, useState } from 'react'
import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

export function LiveTail() {
  const { t, locale } = useI18n()
  const [paused, setPaused] = useState(false)
  const scroll = useRef<HTMLDivElement>(null)
  const [following,setFollowing] = useState(true)
  const [draft, setDraft] = useState({ proxy_id: '', client_id: '', target: '', stage: '', connection_id: '', profile: '' })
  const [filters, setFilters] = useState(draft)
  useEffect(() => { const timer = setTimeout(() => setFilters(draft), 300); return () => clearTimeout(timer) }, [draft])
  const rows = useFetch(signal => api.logs.list({ ...filters, limit: 200 }, signal), [JSON.stringify(filters)], { pollMs: paused ? 0 : 2000 })
  useEffect(()=>{if(following && scroll.current)scroll.current.scrollTop=scroll.current.scrollHeight},[rows.data,following])
  return <section className="space-y-4 rounded-2xl border border-border bg-card p-5">
    <div className="flex flex-wrap items-center justify-between gap-3"><h2 className="text-lg font-semibold">{t('liveTail.title')}</h2><Button variant="outline" onClick={() => setPaused(!paused)}>{t(paused ? 'connections.resume' : 'connections.pause')}</Button></div>
    <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">{(Object.keys(draft) as (keyof typeof draft)[]).map(key => <label key={key} className="grid gap-1 text-sm">{t(`liveTail.${key}`)}<Input value={draft[key]} onChange={e => setDraft({ ...draft, [key]: e.target.value })} /></label>)}</div>
    {rows.error && <p role="alert" className="text-sm text-destructive">{rows.error} <Button variant="outline" onClick={rows.refresh}>{t('common.retry')}</Button></p>}
    {!!rows.data?.dropped && <p className="text-sm text-muted-foreground">{t('liveTail.dropped', { count: rows.data.dropped })}</p>}
    <p className="text-xs text-muted-foreground">{t('liveTail.hint')}</p>
    <Button variant="ghost" disabled={following} onClick={()=>setFollowing(true)}>{t('liveTail.latest')}</Button>
    <div ref={scroll} onScroll={e=>{const el=e.currentTarget;setFollowing(el.scrollHeight-el.scrollTop-el.clientHeight<32)}} className="max-h-96 overflow-auto rounded-md bg-muted p-3 font-mono text-xs"><ul className="space-y-2">{[...(rows.data?.items ?? [])].reverse().map(row => <li className="break-all" key={row.id}><time>{new Date(row.time).toLocaleTimeString(locale)}</time> [{row.level}] {row.stage} {row.target} {row.proxy_id} {row.client_id} {row.message}</li>)}</ul>{!rows.loading && !rows.error && !rows.data?.items.length && <p>{t('liveTail.empty')}</p>}</div>
  </section>
}
