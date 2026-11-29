'use client'

import Link from 'next/link'
import { useGlobalCheckJob } from '@/lib/check-job-context'
import { useI18n } from '@/lib/i18n'
import { Progress } from '@/components/ui/progress'
import { Activity, ArrowUpRight } from 'lucide-react'

export function CheckProgress() {
  const job = useGlobalCheckJob()
  const { t } = useI18n()
  if (!job || (!job.running && !job.progress && !job.error)) return null
  const { done = 0, total = 0, healthy = 0, unhealthy = 0, skipped = 0, persisted = done - skipped } = job.progress ?? {}
  const percentage = total ? Math.min(100, done / total * 100) : 0
  return <section aria-label={t('checkProgress.title')} className="mb-5 rounded-2xl border border-border bg-card px-4 py-3">
    <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
      <p role="status" className="flex items-center gap-2 font-medium tabular-nums"><Activity aria-hidden className="h-4 w-4 text-primary" />{job.error ? t('checkProgress.failed') : job.running ? t('checkProgress.running') : t('checkProgress.finished')} · {done}/{total}</p>
      <Link className="inline-flex items-center gap-1 text-primary hover:underline" href="/diagnostics">{t('checkProgress.view')}<ArrowUpRight aria-hidden className="h-4 w-4" /></Link>
    </div>
    {job.running && <Progress aria-label={t('checkProgress.title')} value={percentage} className="my-3 h-2" />}
    <p className="mt-2 text-sm text-muted-foreground">{t('checkProgress.counts', { healthy, unhealthy, pending: Math.max(0, total - done) })}</p>
    {skipped > 0 && <p className="mt-1 text-sm text-muted-foreground">{t('checkProgress.skipped', { skipped, persisted })}</p>}
    {job.error && <p role="alert" className="mt-2 text-sm text-destructive">{job.error}</p>}
  </section>
}
