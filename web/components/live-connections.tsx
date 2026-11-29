'use client'

import { Checkbox } from '@/components/ui/checkbox'
import { useEffect, useState } from 'react'
import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { useAuth } from '@/lib/auth-context'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { formatBytesI18n } from '@/lib/format-i18n'

export function LiveConnections() {
  const { t, locale } = useI18n()
  const { role } = useAuth()
  const [search, setSearch] = useState('')
  const [query, setQuery] = useState('')
  const [paused, setPaused] = useState(false)
  const [page, setPage] = useState(1)
  const [selected, setSelected] = useState<string[]>([])
  const [confirm, setConfirm] = useState<string[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => { const timer = setTimeout(() => { setQuery(search); setPage(1); setSelected([]) }, 300); return () => clearTimeout(timer) }, [search])
  const list = useFetch(signal => api.connections.list({ search: query, page, size: 50 }, signal), [query, page], { pollMs: paused ? 0 : 2000 })
  const canClose = role === 'admin' || role === 'operator'
  return <section className="space-y-4 rounded-2xl border border-border bg-card p-5">
    <div className="flex flex-wrap items-center justify-between gap-3"><div><h2 className="text-lg font-semibold">{t('connections.title')}</h2><p className="mt-1 text-sm text-muted-foreground">{t('connections.hint')}</p></div><Button variant="outline" onClick={() => setPaused(!paused)}>{t(paused ? 'connections.resume' : 'connections.pause')}</Button></div>
    <div className="flex flex-wrap gap-2"><Input value={search} onChange={e => setSearch(e.target.value)} aria-label={t('connections.search')} placeholder={t('connections.search')} className="sm:max-w-sm" /><Button variant="outline" onClick={list.refresh}>{t('common.refresh')}</Button>{canClose && <Button variant="destructive" disabled={!selected.length || busy} onClick={() => setConfirm([...selected])}>{t('connections.closeSelected', { count: selected.length })}</Button>}</div>
    {confirm.length > 0 && <div className="space-y-2 rounded-md border border-border p-3"><p className="text-sm">{t('connections.confirm', { count: confirm.length })}</p><div className="flex gap-2"><Button disabled={busy} onClick={async () => { setBusy(true); setError(''); try { await api.connections.close(confirm); setConfirm([]); setSelected([]); await list.refresh() } catch (err) { setError(err instanceof Error ? err.message : t('selections.failed')) } finally { setBusy(false) } }}>{t('common.confirm')}</Button><Button variant="ghost" disabled={busy} onClick={() => setConfirm([])}>{t('common.cancel')}</Button></div></div>}
    {(error || list.error) && <p role="alert" className="text-sm text-destructive">{error || list.error}</p>}
    {list.loading && !list.data && <p role="status">{t('common.loading')}</p>}
    <div className="overflow-x-auto"><table className="w-full text-left text-sm"><thead><tr>{canClose && <th className="px-3 py-2"><Checkbox  aria-label={t('connections.selectPage')} checked={!!list.data?.items.length && list.data.items.every(row => selected.includes(row.id))} onCheckedChange={checked => setSelected((checked === true) ? list.data?.items.map(row => row.id) ?? [] : [])} /></th>}{['client', 'target', 'node', 'rule', 'traffic', 'rate', 'duration', 'stage'].map(key => <th className="whitespace-nowrap px-3 py-2" key={key}>{t(`connections.${key}`)}</th>)}</tr></thead><tbody>{list.data?.items.map(row => <tr key={row.id} className="border-t border-border">
      {canClose && <td className="px-3 py-2"><Checkbox  checked={selected.includes(row.id)} aria-label={`${t('connections.select')} ${row.id}`} onCheckedChange={checked => setSelected(ids => (checked === true) ? [...ids, row.id] : ids.filter(id => id !== row.id))} /></td>}
      <td className="px-3 py-2"><p>{row.clientName || t('common.unknown')}</p><p className="text-xs text-muted-foreground">{row.profile || 'default'}</p></td><td className="px-3 py-2 font-mono">{row.target || '—'}</td><td className="px-3 py-2"><p>{row.nodeName || '—'}</p><p className="font-mono text-xs text-muted-foreground">{row.exitIp}</p></td><td className="px-3 py-2">{row.rule || '*'} · {row.action}</td><td className="whitespace-nowrap px-3 py-2 tabular-nums">↑ {formatBytesI18n(row.upload, locale)}<br />↓ {formatBytesI18n(row.download, locale)}</td><td className="whitespace-nowrap px-3 py-2 tabular-nums">↑ {formatBytesI18n(row.uploadRate, locale)}/s<br />↓ {formatBytesI18n(row.downloadRate, locale)}/s</td><td className="px-3 py-2 tabular-nums">{Math.max(0, Math.floor((Date.now() - new Date(row.startedAt).getTime()) / 1000))}s</td><td className="px-3 py-2">{t(`connections.${row.stage}`)} · {row.attempts}</td>
    </tr>)}</tbody></table></div>
    {!list.loading && !list.error && !list.data?.total && <p className="text-sm text-muted-foreground">{t('connections.empty')}</p>}
    <div className="flex items-center gap-2"><Button variant="outline" disabled={page === 1} onClick={() => { setPage(p => p - 1); setSelected([]) }}>{t('common.previous')}</Button><span className="text-sm">{page} / {Math.max(1, Math.ceil((list.data?.total ?? 0) / 50))}</span><Button variant="outline" disabled={page * 50 >= (list.data?.total ?? 0)} onClick={() => { setPage(p => p + 1); setSelected([]) }}>{t('common.next')}</Button></div>
  </section>
}
