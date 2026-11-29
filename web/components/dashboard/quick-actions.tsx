'use client'

import { useState } from 'react'
import { useRouter } from 'next/navigation'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Progress } from '@/components/ui/progress'
import { cn } from '@/lib/utils'
import { toast } from 'sonner'
import { api, ApiError } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { useAuth } from '@/lib/auth-context'
import {
  Zap,
  RefreshCw,
  Download,
  Settings,
  Loader2,
  CheckCircle2,
  AlertCircle,
} from 'lucide-react'

interface ActionResult {
  success: boolean
  message: string
  details?: string
}

const actions = [
  {
    id: 'probe',
    labelKey: 'quickActions.probeLabel',
    descriptionKey: 'quickActions.probeDesc',
    icon: Zap,
    variant: 'default' as const,
    confirmTitleKey: 'quickActions.probeConfirmTitle',
    confirmDescriptionKey: 'quickActions.probeConfirmDesc',
  },
  {
    id: 'refresh',
    labelKey: 'quickActions.refreshLabel',
    descriptionKey: 'quickActions.refreshDesc',
    icon: RefreshCw,
    variant: 'secondary' as const,
    confirmTitleKey: 'quickActions.refreshConfirmTitle',
    confirmDescriptionKey: 'quickActions.refreshConfirmDesc',
  },
  {
    id: 'import',
    labelKey: 'quickActions.importLabel',
    descriptionKey: 'quickActions.importDesc',
    icon: Download,
    variant: 'secondary' as const,
  },
  {
    id: 'settings',
    labelKey: 'quickActions.settingsLabel',
    descriptionKey: 'quickActions.settingsDesc',
    icon: Settings,
    variant: 'secondary' as const,
  },
]

export function QuickActions() {
  const { role } = useAuth()
  const canEdit = role === 'admin' || role === 'operator'
  const router = useRouter()
  const { t } = useI18n()
  const [loadingId, setLoadingId] = useState<string | null>(null)
  const [confirmDialog, setConfirmDialog] = useState<{
    open: boolean
    actionId: string | null
    title: string
    description: string
  }>({ open: false, actionId: null, title: '', description: '' })
  const [progress, setProgress] = useState(0)
  const [result, setResult] = useState<ActionResult | null>(null)

  const handleAction = (id: string) => {
    const action = actions.find((a) => a.id === id)

    if (id === 'settings') {
      router.push('/settings')
      return
    }

    if (id === 'import') {
      router.push('/sources?tab=import')
      return
    }

    if (action?.confirmTitleKey) {
      setConfirmDialog({
        open: true,
        actionId: id,
        title: t(action.confirmTitleKey),
        description: action.confirmDescriptionKey ? t(action.confirmDescriptionKey) : '',
      })
      return
    }
  }

  const executeAction = async () => {
    const id = confirmDialog.actionId
    if (!id) return

    setConfirmDialog((prev) => ({ ...prev, open: false }))
    setLoadingId(id)
    setProgress(0)
    setResult(null)

    // The backend job runs asynchronously (progress streams over WS to the
    // diagnostics page). Here we only need to confirm the job was started, so
    // there is no fake progress bar — the spinner reflects the start request.
    let actionResult: ActionResult
    try {
      if (id === 'probe') {
        await api.check.start()
        actionResult = {
          success: true,
          message: t('quickActions.probeStartedTitle'),
          details: t('quickActions.probeStartedDesc'),
        }
      } else if (id === 'refresh') {
        await api.sources.refreshAll()
        actionResult = {
          success: true,
          message: t('quickActions.refreshStartedTitle'),
          details: t('quickActions.refreshStartedDesc'),
        }
      } else {
        actionResult = { success: true, message: t('common.confirm'), details: '' }
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('quickActions.actionFailed')
      actionResult = { success: false, message: msg, details: t('quickActions.actionFailedDesc') }
    }

    setProgress(100)
    setResult(actionResult)

    if (actionResult.success) {
      toast.success(actionResult.message, { description: actionResult.details })
    } else {
      toast.error(actionResult.message, { description: actionResult.details })
    }

    // Hold the success/error state briefly so the user sees the outcome, then reset.
    await new Promise((resolve) => setTimeout(resolve, 1200))
    setLoadingId(null)
    setProgress(0)
    setResult(null)
  }

  return (
    <>
      <div className="h-full rounded-2xl border border-border bg-card p-5">
        <div className="mb-3">
          <h3 className="text-sm font-medium text-foreground">{t('quickActions.title')}</h3>
          <p className="text-xs text-muted-foreground">{t('quickActions.subtitle')}</p>
        </div>
        <div className="grid grid-cols-2 gap-2">
          {actions.map((action) => {
            const isLoading = loadingId === action.id
            const isSuccess = result?.success && loadingId === action.id
            const isError = result && !result.success && loadingId === action.id

            return (
              <Button
                key={action.id}
                variant={action.variant}
                className={cn(
                  'h-auto flex-col items-start gap-0.5 p-3 transition-all duration-200',
                  action.id === 'probe' && 'bg-primary hover:bg-primary/90',
                  isSuccess && 'bg-status-healthy hover:bg-status-healthy/90',
                  isError && 'bg-destructive hover:bg-destructive/90'
                )}
                onClick={() => handleAction(action.id)}
                disabled={loadingId !== null || (!canEdit && action.id !== 'settings')}
              >
                {isLoading && !result ? (
                  <Loader2 className="h-4 w-4 animate-spin" />
                ) : isSuccess ? (
                  <CheckCircle2 className="h-4 w-4" />
                ) : isError ? (
                  <AlertCircle className="h-4 w-4" />
                ) : (
                  <action.icon className="h-4 w-4" />
                )}
                <span className="text-xs font-medium">{t(action.labelKey)}</span>
                <span
                  className={cn(
                    'text-[10px] leading-tight',
                    action.id === 'probe' || isSuccess || isError
                      ? 'text-primary-foreground/70'
                      : 'text-muted-foreground'
                  )}
                >
                  {isLoading && !result
                    ? `${Math.round(progress)}%`
                    : t(action.descriptionKey)}
                </span>
              </Button>
            )
          })}
        </div>

        {loadingId && !result && (
          <div className="mt-3 animate-fade-in">
            <Progress value={progress} className="h-1" />
            <p className="mt-1 text-xs text-muted-foreground text-center">
              {t('quickActions.processing')} {Math.round(progress)}%
            </p>
          </div>
        )}
      </div>

      <Dialog open={confirmDialog.open} onOpenChange={(open) => setConfirmDialog((prev) => ({ ...prev, open }))}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{confirmDialog.title}</DialogTitle>
            <DialogDescription>{confirmDialog.description}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="ghost" onClick={() => setConfirmDialog((prev) => ({ ...prev, open: false }))}>
              {t('common.cancel')}
            </Button>
            <Button onClick={executeAction}>
              {t('common.confirm')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}
