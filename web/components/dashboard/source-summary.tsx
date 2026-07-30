'use client'

import { useRouter } from 'next/navigation'
import { mockSources, formatRelativeTime } from '@/lib/mock-data'
import { cn } from '@/lib/utils'
import { ExternalLink, AlertCircle, RefreshCw, CheckCircle, ArrowRight } from 'lucide-react'

const statusIcons = {
  active: CheckCircle,
  error: AlertCircle,
  refreshing: RefreshCw,
}

const statusStyles = {
  active: 'text-status-healthy',
  error: 'text-status-unavailable',
  refreshing: 'text-status-pending animate-spin',
}

const qualityStyles = {
  excellent: 'bg-status-healthy/10 text-status-healthy',
  good: 'bg-chart-2/10 text-chart-2',
  fair: 'bg-status-pending/10 text-status-pending',
  poor: 'bg-status-unavailable/10 text-status-unavailable',
}

export function SourceSummary() {
  const router = useRouter()
  const activeSources = mockSources.filter((s) => s.status === 'active').length
  const totalNodes = mockSources.reduce((acc, s) => acc + s.nodeCount, 0)

  return (
    <div className="h-[280px] flex flex-col rounded-2xl border border-border bg-card p-5">
      <div className="mb-3 flex items-center justify-between">
        <div>
          <h3 className="text-sm font-medium text-foreground">Source Summary</h3>
          <p className="text-xs text-muted-foreground">
            {activeSources} active / {mockSources.length} total
          </p>
        </div>
        <div 
          className="text-right cursor-pointer group"
          onClick={() => router.push('/sources')}
        >
          <p className="text-lg font-semibold text-foreground group-hover:text-primary transition-colors">{totalNodes}</p>
          <p className="text-xs text-muted-foreground flex items-center gap-1">
            Total nodes
            <ArrowRight className="h-3 w-3 opacity-0 -translate-x-1 group-hover:opacity-100 group-hover:translate-x-0 transition-all" />
          </p>
        </div>
      </div>
      <div className="flex-1 space-y-1.5 overflow-auto">
        {mockSources.slice(0, 4).map((source) => {
          const StatusIcon = statusIcons[source.status]
          return (
            <div
              key={source.id}
              className="flex items-center justify-between rounded-lg bg-muted/30 px-3 py-2 transition-colors hover:bg-muted/50 cursor-pointer"
              onClick={() => router.push('/sources')}
            >
              <div className="flex items-center gap-2 min-w-0">
                <StatusIcon
                  className={cn('h-3.5 w-3.5 shrink-0', statusStyles[source.status])}
                />
                <div className="min-w-0">
                  <p className="text-xs font-medium text-foreground truncate">
                    {source.name}
                  </p>
                  <p className="text-[10px] text-muted-foreground">
                    {formatRelativeTime(source.lastRefresh)}
                  </p>
                </div>
              </div>
              <div className="flex items-center gap-2 shrink-0">
                <span
                  className={cn(
                    'rounded px-1.5 py-0.5 text-[10px] font-medium capitalize',
                    qualityStyles[source.quality]
                  )}
                >
                  {source.quality}
                </span>
                <span className="text-xs text-muted-foreground">
                  {source.nodeCount}
                </span>
              </div>
            </div>
          )
        })}
      </div>
      <button 
        className="mt-2 w-full text-center text-xs text-primary hover:text-primary/80 transition-colors py-1"
        onClick={() => router.push('/sources')}
      >
        View all sources
      </button>
    </div>
  )
}
