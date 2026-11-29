'use client'

import { useMemo } from 'react'
import Link from 'next/link'
import { SelectionsManager } from '@/components/selections-manager'
import { AppShell } from '@/components/app-shell'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Badge } from '@/components/ui/badge'
import { useFetch } from '@/hooks/use-fetch'
import { api } from '@/lib/api'
import { CountryTierGroup, RegionGroup } from '@/lib/types'
import { cn } from '@/lib/utils'
import { LayoutGrid, Globe, ArrowRight } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

const TIERS = ['ultrafast', 'fast', 'medium', 'slow', 'auto'] as const

export default function GroupsPage() {
  const { t } = useI18n()
  const country = useFetch<CountryTierGroup[]>(() => api.groups.byCountry(), [])
  const region = useFetch<RegionGroup[]>(() => api.groups.byRegion(), [])

  // Build country × tier matrix.
  const matrix = useMemo(() => {
    const rows = new Map<string, { country: string; code: string; tiers: Record<string, number> }>()
    for (const g of country.data || []) {
      const key = g.countryCode || g.country || '??'
      const label = g.country || g.countryCode || key
      if (!rows.has(key)) rows.set(key, { country: label, code: key, tiers: {} })
      const tier = g.tier || 'auto'
      rows.get(key)!.tiers[tier] = (rows.get(key)!.tiers[tier] || 0) + g.count
    }
    return Array.from(rows.values()).sort((a, b) => a.country.localeCompare(b.country))
  }, [country.data])

  const loading = country.loading || region.loading

  return (
    <AppShell title={t('nav.groups')} subtitle={t('groups.subtitle')}>
      <div className="space-y-6 animate-fade-in">
        <SelectionsManager />
        {/* Country × Speed tier matrix */}
        <div className="rounded-2xl border border-border bg-card p-5">
          <div className="mb-4 flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-muted">
              <LayoutGrid className="h-4 w-4 text-muted-foreground" />
            </div>
            <div>
              <h3 className="text-sm font-medium text-foreground">{t('groups.countryTierTitle')}</h3>
              <p className="text-xs text-muted-foreground">
                {t('groups.countryTierDesc')}
              </p>
            </div>
          </div>

          {country.error ? (
            <div role="alert" className="text-sm text-destructive">{t('common.loadFailed')}: {country.error}<Button variant="outline" className="ml-3" onClick={() => country.refresh()}>{t('common.retry')}</Button></div>
          ) : loading && !country.data ? (
            <Skeleton className="h-48 w-full" />
          ) : matrix.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-12 text-center">
              <LayoutGrid className="h-8 w-8 text-muted-foreground" />
              <p className="mt-3 text-sm font-medium text-foreground">{t('groups.emptyTitle')}</p>
              <p className="mt-1 text-xs text-muted-foreground">
                {t('groups.emptyDesc')}
              </p>
            </div>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full text-sm">
                <thead>
                  <tr className="border-b border-border text-xs text-muted-foreground">
                    <th className="px-3 py-2 text-left font-medium">{t('common.country')}</th>
                    {TIERS.map((tier) => (
                      <th key={tier} className="px-3 py-2 text-right font-medium">
                        {t(`tier.${tier}`)}
                      </th>
                    ))}
                    <th className="px-3 py-2 text-right font-medium">{t('groups.total')}</th>
                  </tr>
                </thead>
                <tbody>
                  {matrix.map((row) => {
                    const total = TIERS.reduce((acc, t) => acc + (row.tiers[t] || 0), 0)
                    if (total === 0) return null
                    return (
                      <tr
                        key={row.country}
                        className="border-b border-border last:border-0 transition-colors hover:bg-muted/30"
                      >
                        <td className="px-3 py-2.5 font-medium text-foreground">
                          {row.country}
                        </td>
                        {TIERS.map((t) => {
                          const count = row.tiers[t] || 0
                          return (
                            <td key={t} className="px-3 py-2.5 text-right">
                              {count > 0 ? (
                                <Link
                                  href={`/nodes/?country=${encodeURIComponent(row.code)}&tier=${t}`}
                                  className="inline-flex rounded-md px-2 py-0.5 text-foreground transition-colors hover:bg-primary/10 hover:text-primary"
                                >
                                  {count}
                                </Link>
                              ) : (
                                <span className="text-muted-foreground/40">—</span>
                              )}
                            </td>
                          )
                        })}
                        <td className="px-3 py-2.5 text-right">
                          <Link
                            href={`/nodes/?country=${encodeURIComponent(row.code)}`}
                            className="inline-flex items-center gap-1 font-medium text-primary"
                          >
                            {total}
                            <ArrowRight className="h-3 w-3" />
                          </Link>
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>

        {/* Regional distribution */}
        <div className="rounded-2xl border border-border bg-card p-5">
          <div className="mb-4 flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-muted">
              <Globe className="h-4 w-4 text-muted-foreground" />
            </div>
            <div>
              <h3 className="text-sm font-medium text-foreground">{t('regionalChart.title')}</h3>
              <p className="text-xs text-muted-foreground">
                {t('groups.regionalDesc')}
              </p>
            </div>
          </div>

          {region.error ? (
            <div role="alert" className="text-sm text-destructive">{t('common.loadFailed')}: {region.error}<Button variant="outline" className="ml-3" onClick={() => region.refresh()}>{t('common.retry')}</Button></div>
          ) : loading && !region.data ? (
            <div className="space-y-2">
              {Array.from({ length: 4 }).map((_, i) => (
                <Skeleton key={i} className="h-10 w-full" />
              ))}
            </div>
          ) : (region.data || []).length === 0 ? (
            <p className="py-6 text-center text-sm text-muted-foreground">{t('groups.noRegions')}</p>
          ) : (
            <div className="space-y-2">
              {(region.data || []).map((r) => {
                const count = r.count || 0
                const healthy = r.healthy || 0
                const pct = count > 0 ? Math.round((healthy / count) * 100) : 0
                return (
                  <div
                    key={r.region || t('groups.other')}
                    className="flex items-center gap-3 rounded-xl border border-border bg-muted/30 p-3"
                  >
                    <div className="flex-1">
                      <div className="flex items-center justify-between">
                        <span className="text-sm font-medium text-foreground">
                          {r.region || t('groups.other')}
                        </span>
                        <span className="text-xs text-muted-foreground">
                          {t('groups.healthyRatio', { healthy, count, pct })}
                        </span>
                      </div>
                      <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-muted">
                        <div
                          className={cn(
                            'h-full rounded-full transition-all',
                            pct >= 80
                              ? 'bg-status-healthy'
                              : pct >= 50
                                ? 'bg-status-pending'
                                : 'bg-status-unavailable',
                          )}
                          style={{ width: `${pct}%` }}
                        />
                      </div>
                    </div>
                    <Link href={`/nodes/?region=${encodeURIComponent(r.region || t('groups.other'))}`}>
                      <Button variant="ghost" size="sm" className="h-8 gap-1 text-xs">
                        {count}
                        <ArrowRight className="h-3 w-3" />
                      </Button>
                    </Link>
                  </div>
                )
              })}
            </div>
          )}
        </div>
      </div>
    </AppShell>
  )
}
