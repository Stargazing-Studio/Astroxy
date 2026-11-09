'use client'

import { useRouter } from 'next/navigation'
import { formatRelativeTimeI18n } from '@/lib/format-i18n'
import { Source } from '@/lib/types'
import { cn } from '@/lib/utils'
import { Skeleton } from '@/components/ui/skeleton'
import { ExternalLink, AlertCircle, RefreshCw, CheckCircle, ArrowRight, Pause } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

const statusIcons: Record<string, React.ElementType> = {
  active: CheckCircle,
  error: AlertCircle,
  refreshing: RefreshCw,
  disabled: Pause,
}

const statusStyles: Record<string, string> = {
  active: 'text-status-healthy',
  error: 'text-status-unavailable',
  refreshing: 'text-status-pending animate-spin',
  disabled: 'text-muted-foreground',
}

const qualityStyles: Record<string, string> = {
  excellent: 'bg-status-healthy/10 text-status-healthy',
  good: 'bg-chart-2/10 text-chart-2',
  fair: 'bg-status-pending/10 text-status-pending',
  poor: 'bg-status-unavailable/10 text-status-unavailable',
  unknown: 'bg-muted text-muted-foreground',
}

interface SourceSummaryProps {
  sources?: Source[] | null
  loading?: boolean
}

export function SourceSummary({ sources, loading }: SourceSummaryProps) {
  const router = useRouter()
  const { t, locale } = useI18n()
  const list = sources && sources.length > 0 ? sources : []
  const activeSources = list.filter((s) => s.status === 'active').length
  const totalNodes = list.reduce((acc, s) => acc + (s.nodeCount || 0), 0)

  return (
    <div className="h-[280px] flex flex-col rounded-2xl border border-border bg-card p-5">
      <div className="mb-3 flex items-center justify-between">
        <div>
          <h3 className="text-sm font-medium text-foreground">{t('sourceSummary.title')}</h3>
          <p className="text-xs text-muted-foreground">
            {t('sourceSummary.activeTotal', { active: activeSources, total: list.length })}
          </p>
        </div>
        <div
          className="text-right cursor-pointer group"
          onClick={() => router.push('/sources')}
        >
          <p className="text-lg font-semibold text-foreground group-hover:text-primary transition-colors">{totalNodes}</p>
          <p className="text-xs text-muted-foreground flex items-center gap-1">
            {t('sourceSummary.totalNodes')}
            <ArrowRight className="h-3 w-3 opacity-0 -translate-x-1 group-hover:opacity-100 group-hover:translate-x-0 transition-all" />
          </p>
        </div>
      </div>
      {loading ? (
        <div className="flex-1 space-y-1.5">
          {Array.from({ length: 4 }).map((_, i) => (
            <Skeleton key={i} className="h-[40px] w-full rounded-lg" />
          ))}
        </div>
      ) : list.length === 0 ? (
        <div className="flex flex-1 items-center justify-center text-center">
          <div>
            <p className="text-sm font-medium text-foreground">{t('sourceSummary.emptyTitle')}</p>
            <p className="mt-1 text-xs text-muted-foreground">{t('sourceSummary.emptyDesc')}</p>
          </div>
        </div>
      ) : (
        <div className="flex-1 space-y-1.5 overflow-auto">
          {list.slice(0, 4).map((source) => {
            const StatusIcon = statusIcons[source.status] || AlertCircle
            return (
              <div
                key={source.id}
                className="flex items-center justify-between rounded-lg bg-muted/30 px-3 py-2 transition-colors hover:bg-muted/50 cursor-pointer"
                onClick={() => router.push('/sources')}
              >
                <div className="flex items-center gap-2 min-w-0">
                  <StatusIcon
                    className={cn('h-3.5 w-3.5 shrink-0', statusStyles[source.status] || 'text-muted-foreground')}
                  />
                  <div className="min-w-0">
                    <p className="text-xs font-medium text-foreground truncate">
                      {source.name}
                    </p>
                    <p className="text-[10px] text-muted-foreground">
                      {formatRelativeTimeI18n(source.lastRefresh, locale)}
                    </p>
                  </div>
                </div>
                <div className="flex items-center gap-2 shrink-0">
                  <span
                    className={cn(
                      'rounded px-1.5 py-0.5 text-[10px] font-medium',
                      qualityStyles[source.quality || 'unknown'],
                    )}
                  >
                    {t(`quality.${source.quality || 'unknown'}`)}
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {source.nodeCount}
                  </span>
                </div>
              </div>
            )
          })}
        </div>
      )}
      <button
        className="mt-2 w-full text-center text-xs text-primary hover:text-primary/80 transition-colors py-1"
        onClick={() => router.push('/sources')}
      >
        {t('sourceSummary.viewAll')}
      </button>
    </div>
  )
}
