'use client'

import { useI18n } from '@/lib/i18n'
import type { ProxyNode } from '@/lib/types'

export function NodeCapabilities({ value }: { value: ProxyNode['capabilities'] }) {
  const { t } = useI18n()
  if (!value) return null
  return <section className="space-y-3 rounded-lg border p-4 text-sm">
    <h3 className="font-semibold">{t('capabilities.title')}</h3>
    <dl className="space-y-3">
      {(['probe', 'forward'] as const).map(key => <div key={key} className="space-y-1">
        <dt className="font-medium">{t(`capabilities.${key}`)}</dt>
        <dd className="text-muted-foreground">{value[key].supported ? t('capabilities.supported') : t(`capabilities.reasons.${value[key].reason || 'unsupported_protocol'}`)}</dd>
      </div>)}
      <div className="space-y-1"><dt className="font-medium">{t('capabilities.exports')}</dt>
        <dd className="space-y-1">{Object.entries(value.exports).sort(([a], [b]) => a.localeCompare(b)).map(([format, support]) => <div key={format} className="flex flex-wrap justify-between gap-x-3 text-muted-foreground"><span>{format}</span><span>{support.supported ? t('capabilities.supported') : t('capabilities.reasons.unsupported_export')}</span></div>)}</dd>
      </div>
    </dl>
    {value.insecureTLS && <p className="text-status-pending">{t('capabilities.insecureTLS')}</p>}
    <p className="text-muted-foreground">{t('capabilities.hint')}</p>
  </section>
}
