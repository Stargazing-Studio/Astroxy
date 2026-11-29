'use client'

import type { ScenarioResult } from '@/lib/types'
import { useI18n } from '@/lib/i18n'

export function ScenarioResults({ value }: { value?: ScenarioResult[] }) {
  const { t, locale } = useI18n()
  if (!value?.length) return null
  return <section className="space-y-3 text-sm"><h3 className="font-semibold">{t('scenarios.results')}</h3>{value.map(result => {
    const state = ['stale', 'not_checked'].includes(result.state) ? result.state : Date.parse(result.expiresAt) <= Date.now() ? 'expired' : result.state
    return <div key={result.template.name} className="space-y-1 border-t pt-3">
      <div className="flex flex-wrap justify-between gap-2"><strong>{result.template.name}</strong><span>{t(`scenarios.states.${state}`)}</span></div>
      <p className="break-all text-muted-foreground">{result.template.url}</p>
      {state !== 'not_checked' && <><p>{result.statusCode ? `HTTP ${result.statusCode} · ` : ''}{result.durationMs} ms{result.anonymity && state !== 'stale' && state !== 'expired' ? ` · ${result.anonymity}` : ''}</p>
      <p className="text-muted-foreground">{new Date(result.checkedAt).toLocaleString(locale)} → {new Date(result.expiresAt).toLocaleString(locale)}</p></>}
      {result.error && <p className="break-words text-destructive">{result.error}</p>}
    </div>
  })}</section>
}
