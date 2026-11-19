'use client'

import type { ProbeCoverage as Coverage } from '@/lib/types'
import { useI18n } from '@/lib/i18n'

export function ProbeCoverage({ coverage }: { coverage: Coverage }) {
  const { t } = useI18n()
  return <div className="space-y-1 text-sm">
    <p>{t('probes.currentCoverage', { fresh: coverage.healthy + coverage.unavailable, total: coverage.total })}</p>
    <p className="text-muted-foreground">{t('probes.coverageCounts', { healthy: coverage.healthy, unavailable: coverage.unavailable, stale: coverage.stale, pending: coverage.pending, skipped: coverage.skipped })}</p>
  </div>
}
