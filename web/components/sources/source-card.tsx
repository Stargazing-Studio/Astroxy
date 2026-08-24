'use client'

import { useState, useEffect, useRef } from 'react'
import { cn } from '@/lib/utils'
import { Source } from '@/lib/types'
import { formatRelativeTimeI18n } from '@/lib/format-i18n'
import { api, ApiError, getWSClient } from '@/lib/api'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { toast } from 'sonner'
import {
  CheckCircle,
  AlertCircle,
  RefreshCw,
  MoreVertical,
  ExternalLink,
  Pencil,
  Trash2,
  Clock,
  Loader2,
} from 'lucide-react'
import { useI18n } from '@/lib/i18n'

interface SourceCardProps {
  source: Source
  onEdit?: (source: Source) => void
  onDelete?: (sourceId: string) => void
  onChanged?: () => void
}

const statusIcons = {
  active: CheckCircle,
  error: AlertCircle,
  refreshing: RefreshCw,
}

const statusStyles = {
  active: {
    icon: 'text-status-healthy',
    bg: 'bg-status-healthy/10',
    labelKey: 'sourceCard.statusActive',
  },
  error: {
    icon: 'text-status-unavailable',
    bg: 'bg-status-unavailable/10',
    labelKey: 'sourceCard.statusError',
  },
  refreshing: {
    icon: 'text-status-pending animate-spin',
    bg: 'bg-status-pending/10',
    labelKey: 'sourceCard.statusRefreshing',
  },
}

const qualityStyles = {
  excellent: 'bg-status-healthy/10 text-status-healthy border-status-healthy/20',
  good: 'bg-chart-2/10 text-chart-2 border-chart-2/20',
  fair: 'bg-status-pending/10 text-status-pending border-status-pending/20',
  poor: 'bg-status-unavailable/10 text-status-unavailable border-status-unavailable/20',
}

export function SourceCard({ source, onEdit, onDelete, onChanged }: SourceCardProps) {
  const { t, locale } = useI18n()
  const StatusIcon = statusIcons[source.status]
  const statusStyle = statusStyles[source.status]

  const [isRefreshing, setIsRefreshing] = useState(false)
  const [refreshProgress, setRefreshProgress] = useState(0)
  const [showDeleteDialog, setShowDeleteDialog] = useState(false)
  const [countdown, setCountdown] = useState('')

  // Calculate countdown to next refresh
  useEffect(() => {
    const updateCountdown = () => {
      if (!source.nextRefresh) {
        setCountdown('-')
        return
      }
      const now = Date.now()
      const nextRefreshDate = new Date(source.nextRefresh)
      const diff = nextRefreshDate.getTime() - now

      if (Number.isNaN(nextRefreshDate.getTime())) {
        setCountdown('-')
        return
      }
      if (diff <= 0) {
        setCountdown(t('sourceCard.dueNow'))
        return
      }

      const hours = Math.floor(diff / (1000 * 60 * 60))
      const minutes = Math.floor((diff % (1000 * 60 * 60)) / (1000 * 60))

      if (hours > 0) {
        setCountdown(t('topbar.timeRemaining.hours', { h: hours, m: minutes }))
      } else {
        setCountdown(t('topbar.timeRemaining.minutes', { m: minutes }))
      }
    }

    updateCountdown()
    const interval = setInterval(updateCountdown, 60000)
    return () => clearInterval(interval)
  }, [source.nextRefresh, t])

  const handleRefresh = async () => {
    setIsRefreshing(true)
    setRefreshProgress(0)

    // Visual progress while the refresh job runs in the background.
    const interval = setInterval(() => {
      setRefreshProgress((prev) => {
        if (prev >= 90) {
          clearInterval(interval)
          return prev
        }
        return prev + Math.random() * 20
      })
    }, 200)

    try {
      await api.sources.refresh(source.id)
      setRefreshProgress(100)
      toast.success(t('sourceCard.refreshStarted'), {
        description: t('sourceCard.refreshStartedDesc', { name: source.name }),
      })
      onChanged?.()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('sourceCard.refreshFailed')
      toast.error(t('sourceCard.refreshFailed'), { description: msg })
    } finally {
      clearInterval(interval)
      setTimeout(() => {
        setIsRefreshing(false)
        setRefreshProgress(0)
      }, 500)
    }
  }

  // Stable refs for the WS effect so the subscription persists across parent
  // re-renders. The "refresh all" flow calls sourcesFetch.refresh() on every
  // onChanged, which makes the parent pass a NEW onChanged closure to every
  // card; if onChanged were in the effect deps, the WS subscription would be
  // torn down + re-subscribed on each re-render, racing the fetch.start event
  // and dropping it — so cards never flip to refreshing. Keeping the effect dep
  // to just source.name (stable) subscribes once per card and the callbacks
  // read the latest props via refs.
  const onChangedRef = useRef(onChanged)
  const tRef = useRef(t)
  useEffect(() => {
    onChangedRef.current = onChanged
    tRef.current = t
  }, [onChanged, t])

  // WS subscription: mirror the single-source refresh state during a "refresh
  // all" run. The backend publishes fetch.start (per source, carrying the source
  // name) then fetch.done/fetch.error when each source finishes. Without this,
  // clicking "refresh all" leaves every card idle-looking even though sources
  // are refreshing in the background — only the single-card refresh button
  // showed progress.
  useEffect(() => {
    const ws = getWSClient()
    let animInterval: ReturnType<typeof setInterval> | null = null
    let fallbackTimer: ReturnType<typeof setTimeout> | null = null
    const REFRESH_TIMEOUT_MS = 5 * 60 * 1000
    const startAnim = () => {
      setIsRefreshing(true)
      setRefreshProgress(0)
      animInterval = setInterval(() => {
        setRefreshProgress((prev) => (prev >= 90 ? prev : prev + Math.random() * 20))
      }, 200)
      // Safety net: if fetch.done/error never arrives (e.g. WS drop, backend
      // crash mid-refresh), clear the refreshing state after a timeout so the
      // card doesn't freeze forever.
      if (fallbackTimer) clearTimeout(fallbackTimer)
      fallbackTimer = setTimeout(() => {
        if (animInterval) clearInterval(animInterval)
        animInterval = null
        setRefreshProgress(100)
        onChangedRef.current?.()
        setTimeout(() => {
          setIsRefreshing(false)
          setRefreshProgress(0)
        }, 500)
      }, REFRESH_TIMEOUT_MS)
    }
    const stopAnim = () => {
      if (animInterval) clearInterval(animInterval)
      animInterval = null
      if (fallbackTimer) clearTimeout(fallbackTimer)
      fallbackTimer = null
      setRefreshProgress(100)
      onChangedRef.current?.()
      setTimeout(() => {
        setIsRefreshing(false)
        setRefreshProgress(0)
      }, 500)
    }
    const off = ws.onFetch((e) => {
      if (!e.source || e.source !== source.name) return
      if ('err' in e && e.err) {
        // fetch.error: show failure then clear.
        toast.error(tRef.current('sourceCard.refreshFailed'), { description: e.err })
        stopAnim()
        return
      }
      // fetch.start with a source name = this source just began refreshing.
      // fetch.done with a source name = this source finished (count = nodes).
      // The backend emits fetch.done for both per-source completion and the
      // aggregate "all done" (no source name); we only react to events that
      // carry our source name so the aggregate doesn't double-fire.
      const count = 'count' in e ? e.count : undefined
      if (count !== undefined) {
        // per-source fetch.done (count set, source set) → finished.
        stopAnim()
      } else {
        // fetch.start (no count) → just began.
        startAnim()
      }
    })
    return () => {
      if (animInterval) clearInterval(animInterval)
      if (fallbackTimer) clearTimeout(fallbackTimer)
      off()
    }
  }, [source.name])

  const handleOpenUrl = () => {
    window.open(source.url, '_blank', 'noopener,noreferrer')
  }

  const handleDelete = async () => {
    try {
      await api.sources.remove(source.id)
      onDelete?.(source.id)
      setShowDeleteDialog(false)
      toast.success(t('sourceCard.deletedTitle'), {
        description: t('sourceCard.deletedDesc', { name: source.name }),
      })
      onChanged?.()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('sourceCard.deleteFailed')
      toast.error(t('sourceCard.deleteFailed'), { description: msg })
      setShowDeleteDialog(false)
    }
  }

  return (
    <>
      <div className="group rounded-2xl border border-border bg-card p-5 transition-all duration-200 hover:border-border/80 hover:shadow-lg hover:shadow-black/5">
        <div className="flex items-start justify-between gap-4">
          <div className="flex items-start gap-4 min-w-0">
            <div
              className={cn(
                'flex h-10 w-10 shrink-0 items-center justify-center rounded-lg transition-colors',
                isRefreshing ? 'bg-status-pending/10' : statusStyle.bg
              )}
            >
              {isRefreshing ? (
                <Loader2 className="h-5 w-5 text-status-pending animate-spin" />
              ) : (
                <StatusIcon className={cn('h-5 w-5', statusStyle.icon)} />
              )}
            </div>
            <div className="min-w-0">
              <h3 className="text-sm font-semibold text-foreground">{source.name}</h3>
              <p className="mt-0.5 truncate text-xs text-muted-foreground font-mono max-w-[200px]">
                {source.url}
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            <span
              className={cn(
                'rounded-full border px-2.5 py-0.5 text-[10px] font-medium',
                qualityStyles[(source.quality ?? 'poor') as keyof typeof qualityStyles]
              )}
            >
              {source.quality ? t(`quality.${source.quality}`) : t('quality.poor')}
            </span>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  variant="ghost"
                  size="icon"
                  className="h-8 w-8 opacity-0 group-hover:opacity-100 transition-opacity"
                >
                  <MoreVertical className="h-4 w-4" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onClick={handleRefresh} disabled={isRefreshing}>
                  <RefreshCw className={cn("mr-2 h-4 w-4", isRefreshing && "animate-spin")} />
                  {t('sourceCard.refreshNow')}
                </DropdownMenuItem>
                <DropdownMenuItem onClick={() => onEdit?.(source)}>
                  <Pencil className="mr-2 h-4 w-4" />
                  {t('common.edit')}
                </DropdownMenuItem>
                <DropdownMenuItem onClick={handleOpenUrl}>
                  <ExternalLink className="mr-2 h-4 w-4" />
                  {t('sourceCard.openUrl')}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  className="text-destructive"
                  onClick={() => setShowDeleteDialog(true)}
                >
                  <Trash2 className="mr-2 h-4 w-4" />
                  {t('common.delete')}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>

        {/* Refresh progress */}
        {isRefreshing && (
          <div className="mt-4 animate-fade-in">
            <Progress value={refreshProgress} className="h-1" />
            <p className="mt-1 text-xs text-muted-foreground text-center">
              {t('sourceCard.refreshing')} {Math.round(refreshProgress)}%
            </p>
          </div>
        )}

        {/* Stats */}
        <div className="mt-4 grid grid-cols-3 gap-4">
          <div className="space-y-1">
            <p className="text-xs text-muted-foreground">{t('sourceCard.nodes')}</p>
            <p className="text-lg font-semibold text-foreground">{source.nodeCount}</p>
          </div>
          <div className="space-y-1">
            <p className="text-xs text-muted-foreground">{t('sourceCard.lastRefresh')}</p>
            <p className="text-sm font-medium text-foreground">
              {formatRelativeTimeI18n(source.lastRefresh, locale)}
            </p>
          </div>
          <div className="space-y-1">
            <p className="text-xs text-muted-foreground">{t('sourceCard.nextRefresh')}</p>
            <p className="text-sm font-medium text-primary">
              {countdown}
            </p>
          </div>
        </div>

        {/* Error message */}
        {source.lastError && (
          <div className="mt-4 flex items-start gap-2 rounded-lg border border-status-unavailable/20 bg-status-unavailable/5 p-3">
            <AlertCircle className="h-4 w-4 shrink-0 text-status-unavailable" />
            <div>
              <p className="text-xs font-medium text-status-unavailable">{t('sourceCard.lastError')}</p>
              <p className="mt-0.5 text-xs text-muted-foreground">{source.lastError}</p>
            </div>
          </div>
        )}

        {/* Status indicator */}
        <div className="mt-4 flex items-center justify-between border-t border-border pt-4">
          <div className="flex items-center gap-2">
            <div
              className={cn(
                'h-2 w-2 rounded-full',
                isRefreshing
                  ? 'bg-status-pending animate-pulse'
                  : source.status === 'active'
                    ? 'bg-status-healthy'
                    : source.status === 'error'
                      ? 'bg-status-unavailable'
                      : 'bg-status-pending'
              )}
            />
            <span className="text-xs text-muted-foreground">
              {isRefreshing ? t('sourceCard.statusRefreshing') : t(statusStyle.labelKey)}
            </span>
          </div>
          <Button
            variant="ghost"
            size="sm"
            className="h-7 gap-1.5 text-xs"
            onClick={handleRefresh}
            disabled={isRefreshing}
          >
            <RefreshCw className={cn("h-3 w-3", isRefreshing && "animate-spin")} />
            {t('common.refresh')}
          </Button>
        </div>
      </div>

      {/* Delete confirmation */}
      <AlertDialog open={showDeleteDialog} onOpenChange={setShowDeleteDialog}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('sourceCard.deleteTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {t('sourceCard.deleteConfirm', { name: source.name, count: source.nodeCount })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('common.cancel')}</AlertDialogCancel>
            <AlertDialogAction onClick={handleDelete} className="bg-destructive text-destructive-foreground hover:bg-destructive/90">
              {t('common.delete')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
