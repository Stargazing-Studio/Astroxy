'use client'

import { useState } from 'react'
import { api, NodeListParams } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'

export function NodeAggregation({ params, by }: { params: NodeListParams; by: string }) {
  const { t } = useI18n()
  const [page, setPage] = useState(1)
  const filterKey = JSON.stringify(params)
  const rows = useFetch(signal => api.nodes.aggregate({ ...params, by, page, size: 25 }, signal), [filterKey, by, page])
  if (rows.error) return <p role="alert" className="text-sm text-destructive">{rows.error} <Button onClick={rows.refresh}>{t('common.retry')}</Button></p>
  if (rows.loading) return <p role="status">{t('common.loading')}</p>
  return <div className="space-y-3">
    <p className="text-sm text-muted-foreground">{t('aggregation.hint')}</p>
    <div className="overflow-x-auto rounded-2xl border border-border bg-card"><table className="w-full text-left text-sm">
      <thead className="bg-muted"><tr>{['key', 'nodes', 'healthy', 'exits', 'sources', 'types'].map(key => <th className="px-4 py-3" key={key}>{t(`aggregation.${key}`)}</th>)}</tr></thead>
      <tbody>{rows.data?.items.map(row => <tr className="border-t border-border" key={row.key}><td className="px-4 py-3 font-mono">{row.key === 'unknown' ? t('common.unknown') : row.key}</td><td className="px-4 py-3 tabular-nums">{row.nodes}</td><td className="px-4 py-3 tabular-nums">{row.healthy}</td><td className="px-4 py-3 tabular-nums">{row.uniqueExits}</td><td className="px-4 py-3">{Object.entries(row.sources).map(([name, n]) => `${name || t('common.unknown')}: ${n}`).join(' · ')}</td><td className="px-4 py-3">{Object.entries(row.types).map(([name, n]) => `${name}: ${n}`).join(' · ')}</td></tr>)}</tbody>
    </table></div>
    {!rows.data?.total && <p>{t('selections.noMatches')}</p>}
    <div className="flex gap-2"><Button variant="outline" disabled={page === 1} onClick={() => setPage(p => p - 1)}>{t('common.previous')}</Button><span className="self-center text-sm">{page} / {Math.max(1, Math.ceil((rows.data?.total ?? 0) / 25))}</span><Button variant="outline" disabled={page * 25 >= (rows.data?.total ?? 0)} onClick={() => setPage(p => p + 1)}>{t('common.next')}</Button></div>
  </div>
}
