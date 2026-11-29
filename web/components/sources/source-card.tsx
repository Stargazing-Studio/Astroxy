'use client'

import { useState, useEffect, useRef } from 'react'
import { cn } from '@/lib/utils'
import { Source } from '@/lib/types'
import { formatRelativeTimeI18n } from '@/lib/format-i18n'
import { api, ApiError, getWSClient } from '@/lib/api'
import { Button } from '@/components/ui/button'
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
  Pause,
} from 'lucide-react'
import { useI18n } from '@/lib/i18n'

interface SourceCardProps {
  readOnly?: boolean
  source: Source
  onEdit?: (source: Source) => void
  onDelete?: (sourceId: string) => void
  onChanged?: () => void
}

const statusIcons = {
  active: CheckCircle,
  error: AlertCircle,
  refreshing: RefreshCw,
  disabled: Pause,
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
  disabled: {
    icon: 'text-muted-foreground',
    bg: 'bg-muted',
    labelKey: 'sourceCard.statusDisabled',
  },
}

const qualityStyles = {
  excellent: 'bg-status-healthy/10 text-status-healthy border-status-healthy/20',
  good: 'bg-chart-2/10 text-chart-2 border-chart-2/20',
  fair: 'bg-status-pending/10 text-status-pending border-status-pending/20',
  poor: 'bg-status-unavailable/10 text-status-unavailable border-status-unavailable/20',
  unknown: 'bg-muted text-muted-foreground border-border',
}

export function SourceCard({ source, onEdit, onDelete, onChanged, readOnly = false }: SourceCardProps) {
  const { t, locale } = useI18n()
  const StatusIcon = statusIcons[source.status]
  const statusStyle = statusStyles[source.status]

  const [isRefreshing, setIsRefreshing] = useState(false)
  const [showDeleteDialog, setShowDeleteDialog] = useState(false)
  const [countdown, setCountdown] = useState('')
  const refreshDisabled = readOnly || isRefreshing || source.status === 'disabled' || source.enabled === false || source.type === 'manual'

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
    if (refreshDisabled) return
    setIsRefreshing(true)
    try {
      await api.sources.refresh(source.id)
      toast.success(t('sourceCard.refreshCompleted'))
      onChanged?.()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('sourceCard.refreshFailed')
      toast.error(t('sourceCard.refreshFailed'), { description: msg })
    } finally {
      setIsRefreshing(false)
    }
  }

  const onChangedRef = useRef(onChanged)
  const tRef = useRef(t)
  useEffect(() => {
    onChangedRef.current = onChanged
    tRef.current = t
  }, [onChanged, t])

  useEffect(() => {
    let fallbackTimer: ReturnType<typeof setTimeout> | undefined
    const off = getWSClient().onFetch((event, type) => {
      if (event.sourceId ? event.sourceId !== source.id : !event.source || event.source !== source.name) return
      if (fallbackTimer) clearTimeout(fallbackTimer)
      if (type === 'fetch.start') {
        setIsRefreshing(true)
        fallbackTimer = setTimeout(() => {
          setIsRefreshing(false)
          onChangedRef.current?.()
        }, 5 * 60 * 1000)
      } else {
        setIsRefreshing(false)
        onChangedRef.current?.()
        if (type === 'fetch.error' && 'err' in event) {
          toast.error(tRef.current('sourceCard.refreshFailed'), { description: event.err })
        }
      }
    })
    return () => {
      if (fallbackTimer) clearTimeout(fallbackTimer)
      off()
    }
  }, [source.id, source.name])

  const handleOpenUrl = () => {
    window.open(source.url, '_blank', 'noopener,noreferrer')
  }

  const handleDelete = async () => {
    if (readOnly) return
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
              <h3 className="break-words text-sm font-semibold text-foreground">{source.name}</h3>
              <p className="mt-0.5 truncate text-xs text-muted-foreground font-mono max-w-[200px]">
                {source.url}
              </p>
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-2">
            <span
              className={cn(
                'whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[10px] font-medium',
                qualityStyles[source.quality ?? 'unknown']
              )}
            >
              {t(`quality.${source.quality || 'unknown'}`)}
            </span>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  variant="ghost"
                  size="icon"
                  className="h-8 w-8"
                  aria-label={`${t('common.actions')}: ${source.name}`}
                >
                  <MoreVertical className="h-4 w-4" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onClick={handleRefresh} disabled={refreshDisabled}>
                  <RefreshCw className={cn("mr-2 h-4 w-4", isRefreshing && "animate-spin")} />
                  {t('sourceCard.refreshNow')}
                </DropdownMenuItem>
                <DropdownMenuItem disabled={readOnly || source.type === 'manual'} onClick={() => onEdit?.(source)}>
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
                  disabled={readOnly}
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
          <div role="status" className="mt-4 flex items-center justify-center gap-2 text-xs text-muted-foreground">
            <Loader2 className="h-3 w-3 animate-spin" />
            <span>{t('sourceCard.refreshing')}</span>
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

        {source.lastYield && !source.lastYield.at.startsWith('0001') && <div className="mt-4 space-y-2 border-t pt-3 text-sm">
          <p className="font-medium">{t('sourceYield.latest')}</p>
          <p className="text-muted-foreground">{t('sourceYield.counts', { parsed: source.lastYield.parsed, added: source.lastYield.new, existing: source.lastYield.existing, duplicate: source.lastYield.duplicate, skipped: source.lastYield.skipped })}</p>
        </div>}
        {source.qualityUpdatedAt && <div className="mt-3 space-y-1 text-sm">
          <p>{t('sourceYield.contribution', { associated: source.associatedCount ?? 0, healthy: source.healthyCount ?? 0, scored: source.scoredCount ?? 0, high: source.highQualityCount ?? 0 })}</p>
          <p className="text-muted-foreground">{t('sourceYield.updated', { time: formatRelativeTimeI18n(source.qualityUpdatedAt, locale) })}</p>
        </div>}
        {!!source.consecutiveErrors && <p className="mt-3 text-sm text-destructive">{t('sourceYield.errors', { count: source.consecutiveErrors })}</p>}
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
                    : source.status === 'disabled'
                      ? 'bg-muted-foreground'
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
            disabled={refreshDisabled}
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
