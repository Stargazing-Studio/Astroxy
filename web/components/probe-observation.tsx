'use client'

import type { ProbeObservation } from '@/lib/types'
import { useI18n } from '@/lib/i18n'

export function ProbeObservationDetails({ observation }: { observation: ProbeObservation }) {
  const { t, locale } = useI18n()
  return <section className="space-y-3">
    <h3 className="text-sm font-semibold">{t('observation.title')}</h3>
    {observation.skipped && <p className="text-sm text-status-pending">{t(`checkBlocked.${observation.skipped}`)}</p>}
    <p className="text-sm text-muted-foreground">{t('observation.summary', { time: new Date(observation.checkedAt).toLocaleString(locale), duration: observation.durationMs })}</p>
    <p className="text-sm text-muted-foreground">{t('observation.scope')}</p>
    <ul className="divide-y rounded-lg border px-4">
      {observation.steps.map((step, index) => <li key={index} className="space-y-1 py-3 text-sm">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="font-medium">{t(`observation.stages.${step.stage}`)}</span>
          <span>{t(`observation.states.${step.state}`)}</span>
        </div>
        {step.target && <p className="break-all">{step.target}</p>}
        {step.state !== 'not_tested' && <p className="text-muted-foreground">{t('observation.timing', { duration: step.durationMs, budget: step.timeoutMs ?? 0 })}</p>}
        {step.error && <p className="break-words text-destructive">{step.error}</p>}
      </li>)}
    </ul>
  </section>
}
