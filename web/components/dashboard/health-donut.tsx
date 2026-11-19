'use client'

import { Cell, Pie, PieChart, ResponsiveContainer } from 'recharts'
import { DashboardStats } from '@/lib/types'
import { Skeleton } from '@/components/ui/skeleton'
import { useI18n } from '@/lib/i18n'

interface HealthDonutProps {
  stats?: DashboardStats | null
  loading?: boolean
}

export function HealthDonut({ stats, loading }: HealthDonutProps) {
  const { t } = useI18n()
  const healthyNodes = stats?.healthyNodes ?? 0
  const pendingNodes = stats?.pendingNodes ?? 0
  const unavailableNodes = stats?.unavailableNodes ?? 0
  const blacklistedNodes = stats?.blacklistedNodes ?? 0
  const totalNodes = stats?.totalNodes ?? 0

  const data = [
    { nameKey: 'status.healthy', value: healthyNodes, color: 'var(--status-healthy)' },
    { nameKey: 'status.pending', value: pendingNodes, color: 'var(--status-pending)' },
    { nameKey: 'status.unavailable', value: unavailableNodes, color: 'var(--status-unavailable)' },
    { nameKey: 'status.blacklisted', value: blacklistedNodes, color: 'var(--status-blacklisted)' },
  ]

  const healthyPercentage = totalNodes > 0 ? Math.round((healthyNodes / totalNodes) * 100) : 0

  return (
    <div className="flex h-[280px] flex-col rounded-2xl border border-border bg-card p-5">
      <div className="mb-4">
        <h3 className="text-sm font-medium text-foreground">{t('healthDonut.title')}</h3>
        <p className="text-xs text-muted-foreground">{t('healthDonut.subtitle')}</p>
      </div>
      {loading ? (
        <Skeleton className="flex-1 w-full" />
      ) : (
        <div className="flex flex-1 flex-wrap items-center justify-center gap-3">
          <div className="relative h-[130px] w-[130px] shrink-0">
            <ResponsiveContainer width="100%" height="100%">
              <PieChart>
                <Pie
                  data={data}
                  cx="50%"
                  cy="50%"
                  innerRadius={40}
                  outerRadius={58}
                  paddingAngle={3}
                  dataKey="value"
                  strokeWidth={0}
                >
                  {data.map((entry, index) => (
                    <Cell key={`cell-${index}`} fill={entry.color} />
                  ))}
                </Pie>
              </PieChart>
            </ResponsiveContainer>
            <div className="absolute inset-0 flex flex-col items-center justify-center">
              <span className="text-xl font-bold text-foreground">{healthyPercentage}%</span>
              <span className="text-xs text-muted-foreground">{t('status.healthy')}</span>
            </div>
          </div>
          <div className="flex flex-col gap-2">
            {data.map((item) => (
              <div key={item.nameKey} className="flex items-center gap-2">
                <div
                  className="h-2 w-2 rounded-full"
                  style={{ backgroundColor: item.color }}
                />
                <span className="text-xs text-muted-foreground">{t(item.nameKey)}</span>
                <span className="text-xs font-medium text-foreground">{item.value}</span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}
