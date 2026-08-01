'use client'

import { useRouter } from 'next/navigation'
import { cn } from '@/lib/utils'
import { formatRelativeTimeI18n } from '@/lib/format-i18n'
import { HealthEvent } from '@/lib/types'
import { Skeleton } from '@/components/ui/skeleton'
import { AlertCircle, CheckCircle, XCircle, Ban } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

const eventIcons = {
  healthy: CheckCircle,
  unhealthy: XCircle,
  recovered: CheckCircle,
  blacklisted: Ban,
}

const eventStyles = {
  healthy: 'text-status-healthy bg-status-healthy/10',
  unhealthy: 'text-status-unavailable bg-status-unavailable/10',
  recovered: 'text-status-healthy bg-status-healthy/10',
  blacklisted: 'text-status-blacklisted bg-status-blacklisted/10',
}

interface RecentEventsProps {
  events?: HealthEvent[] | null
  loading?: boolean
}

export function RecentEvents({ events, loading }: RecentEventsProps) {
  const router = useRouter()
  const { t, locale } = useI18n()
  const list = (events && events.length > 0 ? events : []).slice(0, 4)

  return (
    <div className="rounded-2xl border border-border bg-card p-5">
      <div className="mb-3 flex items-center justify-between">
        <div>
          <h3 className="text-sm font-medium text-foreground">{t('recentEvents.title')}</h3>
          <p className="text-xs text-muted-foreground">{t('recentEvents.subtitle')}</p>
        </div>
        <button
          className="text-xs text-primary hover:text-primary/80 transition-colors"
          onClick={() => router.push('/diagnostics')}
        >
          {t('recentEvents.viewAll')}
        </button>
      </div>
      {loading ? (
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-4">
          {Array.from({ length: 4 }).map((_, i) => (
            <Skeleton key={i} className="h-[68px] w-full rounded-lg" />
          ))}
        </div>
      ) : list.length === 0 ? (
        <div className="flex flex-col items-center justify-center rounded-lg bg-muted/30 py-8 text-center">
          <p className="text-sm font-medium text-foreground">{t('recentEvents.emptyTitle')}</p>
          <p className="mt-1 text-xs text-muted-foreground">
            {t('recentEvents.emptyDesc')}
          </p>
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-4">
          {list.map((event) => {
            const Icon = eventIcons[event.type] || AlertCircle
            return (
              <div
                key={event.id}
                className="flex items-start gap-2 rounded-lg bg-muted/30 px-3 py-2 transition-colors hover:bg-muted/50 cursor-pointer"
                onClick={() => router.push(`/nodes?search=${encodeURIComponent(event.nodeName)}`)}
              >
                <div
                  className={cn(
                    'flex h-6 w-6 shrink-0 items-center justify-center rounded-lg',
                    eventStyles[event.type] || eventStyles.unhealthy,
                  )}
                >
                  <Icon className="h-3 w-3" />
                </div>
                <div className="flex-1 min-w-0">
                  <div className="flex items-center justify-between gap-1">
                    <span className="text-xs font-medium text-foreground truncate">
                      {event.nodeName}
                    </span>
                    <span className="text-[10px] text-muted-foreground shrink-0">
                      {formatRelativeTimeI18n(event.timestamp, locale)}
                    </span>
                  </div>
                  <p className="text-[10px] text-muted-foreground truncate">
                    {event.message}
                  </p>
                </div>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
