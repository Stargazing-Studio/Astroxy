'use client'

import { useRouter } from 'next/navigation'
import { cn } from '@/lib/utils'
import { mockHealthEvents, formatRelativeTime } from '@/lib/mock-data'
import { AlertCircle, CheckCircle, XCircle, Ban } from 'lucide-react'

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

export function RecentEvents() {
  const router = useRouter()

  return (
    <div className="rounded-2xl border border-border bg-card p-5">
      <div className="mb-3 flex items-center justify-between">
        <div>
          <h3 className="text-sm font-medium text-foreground">Recent Events</h3>
          <p className="text-xs text-muted-foreground">Health check activity</p>
        </div>
        <button 
          className="text-xs text-primary hover:text-primary/80 transition-colors"
          onClick={() => router.push('/diagnostics')}
        >
          View all
        </button>
      </div>
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-4">
        {mockHealthEvents.slice(0, 4).map((event) => {
          const Icon = eventIcons[event.type]
          return (
            <div
              key={event.id}
              className="flex items-start gap-2 rounded-lg bg-muted/30 px-3 py-2 transition-colors hover:bg-muted/50 cursor-pointer"
              onClick={() => router.push(`/nodes?search=${encodeURIComponent(event.nodeName)}`)}
            >
              <div
                className={cn(
                  'flex h-6 w-6 shrink-0 items-center justify-center rounded-lg',
                  eventStyles[event.type]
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
                    {formatRelativeTime(event.timestamp)}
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
    </div>
  )
}
