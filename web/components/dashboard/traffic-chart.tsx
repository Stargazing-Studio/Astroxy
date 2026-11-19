'use client'

import { useMemo } from 'react'
import {
  Area,
  AreaChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { formatBytesI18n } from '@/lib/format-i18n'
import { TrafficData } from '@/lib/types'
import { Skeleton } from '@/components/ui/skeleton'
import { useI18n } from '@/lib/i18n'

interface TrafficChartProps {
  data?: TrafficData[] | null
  loading?: boolean
  liveUpload?: number
  liveDownload?: number
}

export function TrafficChart({ data, loading, liveUpload, liveDownload }: TrafficChartProps) {
  const { t, locale } = useI18n()
  const chartData = useMemo(() => {
    const src = data && data.length > 0 ? data : []
    return src.map((item) => ({
      ...item,
      time: new Date(item.timestamp).toLocaleTimeString(locale, {
        hour: '2-digit',
        minute: '2-digit',
        hour12: false,
      }),
    }))
  }, [data, locale])

  // When we have live WS values, append/replace the latest bucket so the
  // chart reflects real-time traffic without waiting for the next poll.
  const displayData = useMemo(() => {
    if (liveUpload === undefined && liveDownload === undefined) return chartData
    if (chartData.length === 0) return chartData
    const now = new Date().toLocaleTimeString(locale, {
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    })
    return [...chartData.slice(0, -1), { ...chartData[chartData.length - 1], time: now, upload: liveUpload ?? chartData[chartData.length - 1].upload, download: liveDownload ?? chartData[chartData.length - 1].download }]
  }, [chartData, liveUpload, liveDownload, locale])

  return (
    <div className="rounded-2xl border border-border bg-card p-5">
      <div className="mb-4 flex items-center justify-between">
        <div>
          <h3 className="text-sm font-medium text-foreground">{t('trafficChart.title')}</h3>
          <p className="text-xs text-muted-foreground">{t('trafficChart.subtitle')}</p>
        </div>
        <div className="flex items-center gap-4">
          <div className="flex items-center gap-2">
            <div className="h-2 w-2 rounded-full bg-chart-1" />
            <span className="text-xs text-muted-foreground">{t('trafficChart.upload')}</span>
          </div>
          <div className="flex items-center gap-2">
            <div className="h-2 w-2 rounded-full bg-chart-2" />
            <span className="text-xs text-muted-foreground">{t('trafficChart.download')}</span>
          </div>
        </div>
      </div>
      <div className="h-[200px]">
        {loading ? (
          <Skeleton className="h-full w-full" />
        ) : (
          <ResponsiveContainer width="100%" height="100%">
            <AreaChart data={displayData} margin={{ top: 5, right: 5, left: 0, bottom: 0 }}>
              <defs>
                <linearGradient id="uploadGradient" x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor="var(--primary)" stopOpacity={0.3} />
                  <stop offset="100%" stopColor="var(--primary)" stopOpacity={0} />
                </linearGradient>
                <linearGradient id="downloadGradient" x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor="var(--status-healthy)" stopOpacity={0.3} />
                  <stop offset="100%" stopColor="var(--status-healthy)" stopOpacity={0} />
                </linearGradient>
              </defs>
              <XAxis
                dataKey="time"
                axisLine={false}
                tickLine={false}
                tick={{ fontSize: 10, fill: 'var(--muted-foreground)' }}
                interval="preserveStartEnd"
              />
              <YAxis
                axisLine={false}
                tickLine={false}
                tick={{ fontSize: 10, fill: 'var(--muted-foreground)' }}
                tickFormatter={(value) => formatBytesI18n(value, locale).split(' ')[0]}
                width={40}
              />
              <Tooltip
                content={({ active, payload, label }) => {
                  if (!active || !payload) return null
                  return (
                    <div className="rounded-lg border border-border bg-popover px-3 py-2 shadow-lg">
                      <p className="text-xs font-medium text-foreground">{label}</p>
                      {payload.map((entry, index) => (
                        <p key={index} className="text-xs text-muted-foreground">
                          {entry.name}: {formatBytesI18n(entry.value as number, locale)}
                        </p>
                      ))}
                    </div>
                  )
                }}
              />
              <Area
                type="monotone"
                dataKey="upload"
                name={t('trafficChart.upload')}
                stroke="var(--primary)"
                strokeWidth={2}
                fill="url(#uploadGradient)"
              />
              <Area
                type="monotone"
                dataKey="download"
                name={t('trafficChart.download')}
                stroke="var(--status-healthy)"
                strokeWidth={2}
                fill="url(#downloadGradient)"
              />
            </AreaChart>
          </ResponsiveContainer>
        )}
      </div>
    </div>
  )
}
