'use client'

import { Bar, BarChart, ResponsiveContainer, XAxis, YAxis, Tooltip } from 'recharts'
import { RegionGroup } from '@/lib/types'
import { Skeleton } from '@/components/ui/skeleton'
import { useI18n } from '@/lib/i18n'

interface RegionalChartProps {
  data?: RegionGroup[] | null
  loading?: boolean
}

export function RegionalChart({ data, loading }: RegionalChartProps) {
  const { t } = useI18n()
  return (
    <div className="flex h-[280px] flex-col rounded-2xl border border-border bg-card p-5">
      <div className="mb-4">
        <h3 className="text-sm font-medium text-foreground">{t('regionalChart.title')}</h3>
        <p className="text-xs text-muted-foreground">{t('regionalChart.subtitle')}</p>
      </div>
      {loading ? (
        <Skeleton className="flex-1 w-full" />
      ) : (
        <>
          <div className="flex-1 min-h-0">
            <ResponsiveContainer width="100%" height="100%">
              <BarChart
                data={data && data.length > 0 ? data : []}
                layout="vertical"
                margin={{ top: 0, right: 0, left: 0, bottom: 0 }}
              >
                <XAxis type="number" hide />
                <YAxis
                  type="category"
                  dataKey="region"
                  axisLine={false}
                  tickLine={false}
                  tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
                  width={100}
                />
                <Tooltip
                  content={({ active, payload }) => {
                    if (!active || !payload || !payload[0]) return null
                    const d = payload[0].payload as RegionGroup
                    return (
                      <div className="rounded-lg border border-border bg-popover px-3 py-2 shadow-lg">
                        <p className="text-xs font-medium text-foreground">{d.region}</p>
                        <p className="text-xs text-muted-foreground">
                          {t('regionalChart.tooltip', { total: d.count, healthy: d.healthy })}
                        </p>
                      </div>
                    )
                  }}
                />
                <Bar
                  dataKey="count"
                  fill="var(--secondary)"
                  radius={[0, 4, 4, 0]}
                  barSize={20}
                />
                <Bar
                  dataKey="healthy"
                  fill="var(--status-healthy)"
                  radius={[0, 4, 4, 0]}
                  barSize={20}
                />
              </BarChart>
            </ResponsiveContainer>
          </div>
          <div className="mt-3 flex items-center justify-center gap-4">
            <div className="flex items-center gap-2">
              <div className="h-2 w-2 rounded-full bg-primary/30" />
              <span className="text-xs text-muted-foreground">{t('regionalChart.total')}</span>
            </div>
            <div className="flex items-center gap-2">
              <div className="h-2 w-2 rounded-full bg-status-healthy" />
              <span className="text-xs text-muted-foreground">{t('status.healthy')}</span>
            </div>
          </div>
        </>
      )}
    </div>
  )
}
