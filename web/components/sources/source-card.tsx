'use client'

import { useState, useEffect } from 'react'
import { cn } from '@/lib/utils'
import { Source } from '@/lib/types'
import { formatRelativeTime } from '@/lib/format'
import { api, ApiError } from '@/lib/api'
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
    label: 'Active',
  },
  error: {
    icon: 'text-status-unavailable',
    bg: 'bg-status-unavailable/10',
    label: 'Error',
  },
  refreshing: {
    icon: 'text-status-pending animate-spin',
    bg: 'bg-status-pending/10',
    label: 'Refreshing',
  },
}

const qualityStyles = {
  excellent: 'bg-status-healthy/10 text-status-healthy border-status-healthy/20',
  good: 'bg-chart-2/10 text-chart-2 border-chart-2/20',
  fair: 'bg-status-pending/10 text-status-pending border-status-pending/20',
  poor: 'bg-status-unavailable/10 text-status-unavailable border-status-unavailable/20',
}

export function SourceCard({ source, onEdit, onDelete, onChanged }: SourceCardProps) {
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
        setCountdown('Due now')
        return
      }

      const hours = Math.floor(diff / (1000 * 60 * 60))
      const minutes = Math.floor((diff % (1000 * 60 * 60)) / (1000 * 60))

      if (hours > 0) {
        setCountdown(`${hours}h ${minutes}m`)
      } else {
        setCountdown(`${minutes}m`)
      }
    }

    updateCountdown()
    const interval = setInterval(updateCountdown, 60000)
    return () => clearInterval(interval)
  }, [source.nextRefresh])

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
      toast.success('Source refresh started', {
        description: `${source.name} is refreshing`,
      })
      onChanged?.()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Refresh failed'
      toast.error('Refresh failed', { description: msg })
    } finally {
      clearInterval(interval)
      setTimeout(() => {
        setIsRefreshing(false)
        setRefreshProgress(0)
      }, 500)
    }
  }

  const handleOpenUrl = () => {
    window.open(source.url, '_blank')
  }

  const handleDelete = async () => {
    try {
      await api.sources.remove(source.id)
      onDelete?.(source.id)
      setShowDeleteDialog(false)
      toast.success('Source deleted', {
        description: `${source.name} has been removed`,
      })
      onChanged?.()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Delete failed'
      toast.error('Delete failed', { description: msg })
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
                'rounded-full border px-2.5 py-0.5 text-[10px] font-medium capitalize',
                qualityStyles[source.quality]
              )}
            >
              {source.quality}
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
                  Refresh Now
                </DropdownMenuItem>
                <DropdownMenuItem onClick={() => onEdit?.(source)}>
                  <Pencil className="mr-2 h-4 w-4" />
                  Edit
                </DropdownMenuItem>
                <DropdownMenuItem onClick={handleOpenUrl}>
                  <ExternalLink className="mr-2 h-4 w-4" />
                  Open URL
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem 
                  className="text-destructive"
                  onClick={() => setShowDeleteDialog(true)}
                >
                  <Trash2 className="mr-2 h-4 w-4" />
                  Delete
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
              Refreshing... {Math.round(refreshProgress)}%
            </p>
          </div>
        )}

        {/* Stats */}
        <div className="mt-4 grid grid-cols-3 gap-4">
          <div className="space-y-1">
            <p className="text-xs text-muted-foreground">Nodes</p>
            <p className="text-lg font-semibold text-foreground">{source.nodeCount}</p>
          </div>
          <div className="space-y-1">
            <p className="text-xs text-muted-foreground">Last Refresh</p>
            <p className="text-sm font-medium text-foreground">
              {formatRelativeTime(source.lastRefresh)}
            </p>
          </div>
          <div className="space-y-1">
            <p className="text-xs text-muted-foreground">Next Refresh</p>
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
              <p className="text-xs font-medium text-status-unavailable">Last Error</p>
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
              {isRefreshing ? 'Refreshing' : statusStyle.label}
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
            Refresh
          </Button>
        </div>
      </div>

      {/* Delete confirmation */}
      <AlertDialog open={showDeleteDialog} onOpenChange={setShowDeleteDialog}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete Source</AlertDialogTitle>
            <AlertDialogDescription>
              Are you sure you want to delete "{source.name}"? This will also remove all {source.nodeCount} nodes from this source. This action cannot be undone.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={handleDelete} className="bg-destructive text-destructive-foreground hover:bg-destructive/90">
              Delete
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
