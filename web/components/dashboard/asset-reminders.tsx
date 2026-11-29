'use client'

import Link from 'next/link'
import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'

export function AssetReminders() {
  const { t, locale } = useI18n()
  const due = useFetch(signal => api.assets.due(signal), [])
  if (due.error) return <div role="alert" className="text-sm text-destructive">{t('assets.loadFailed')} <Button size="sm" variant="outline" onClick={due.refresh}>{t('common.retry')}</Button></div>
  if (!due.data?.total) return null
  return <section className="rounded-2xl border border-border bg-card p-5">
    <h2 className="text-sm font-semibold">{t('assets.dueTitle', { count: due.data.total })}</h2>
    <ul className="mt-3 max-h-64 divide-y divide-border overflow-y-auto">{due.data.items.map(item => <li key={`${item.kind}:${item.id}`} className="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
      <Link className="min-w-0 break-all text-primary underline underline-offset-4" href={item.kind === 'node' ? `/nodes?search=${encodeURIComponent(item.name)}` : '/sources'}>{item.name}</Link>
      <span>{item.asset.vendor} · {new Date(item.asset.expiresAt!).toLocaleDateString(locale, { timeZone: 'UTC' })}</span>
    </li>)}</ul>
  </section>
}
