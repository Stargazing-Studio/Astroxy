'use client'

import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'

const categories = ['healthy', 'failed', 'pending', 'expired', 'unsupported', 'blocked', 'disabled', 'blacklisted'] as const

export function CheckCoverage() {
  const { t, locale } = useI18n()
  const result = useFetch(signal => api.diagnostics.checkCoverage(signal), [], { pollMs: 30000 })
  const data = result.data
  return <section className="space-y-4 rounded-2xl border border-border bg-card p-5" aria-labelledby="check-coverage-title">
    <div className="flex flex-wrap items-center justify-between gap-3">
      <h3 id="check-coverage-title" className="font-semibold">{t('checkCoverage.title')}</h3>
      <Button variant="outline" size="sm" disabled={result.loading} onClick={() => void result.refresh()}>{t('common.refresh')}</Button>
    </div>
    {result.loading && !data && <p role="status" className="text-sm text-muted-foreground">{t('common.loading')}</p>}
    {result.error && <p role="alert" className="text-sm text-destructive">{result.error}</p>}
    {data && <>
      <p className="text-sm">{t('checkCoverage.total', { count: data.total.toLocaleString(locale) })}</p>
      <dl className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-4">
        {categories.map(key => <div key={key}><dt className="text-sm text-muted-foreground">{t(`checkCoverage.${key}`)}</dt><dd className="mt-1 text-lg font-semibold tabular-nums">{data[key].toLocaleString(locale)}</dd></div>)}
      </dl>
      <p className="max-w-3xl text-sm text-muted-foreground">{t('checkCoverage.hint')}</p>
    </>}
  </section>
}
