'use client'

import { useRouter } from 'next/navigation'
import { Button } from '@/components/ui/button'
import { Clock, LogIn, Home } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

export default function SessionExpiredPage() {
  const router = useRouter()
  const { t } = useI18n()

  return (
    <div className="relative flex min-h-screen items-center justify-center overflow-hidden bg-background">
      {/* Background effects */}
      <div className="pointer-events-none absolute inset-0">
        <div className="absolute left-1/4 top-1/4 h-[500px] w-[500px] -translate-x-1/2 -translate-y-1/2 rounded-full bg-chart-4/5 blur-3xl" />
        <div className="absolute bottom-1/4 right-1/4 h-[400px] w-[400px] translate-x-1/2 translate-y-1/2 rounded-full bg-muted/20 blur-3xl" />
      </div>

      <div className="relative z-10 w-full max-w-[420px] px-4">
        <div className="animate-slide-up rounded-3xl border border-border bg-card/80 p-8 shadow-2xl backdrop-blur-xl text-center">
          {/* Icon */}
          <div className="mx-auto mb-6 flex h-16 w-16 items-center justify-center rounded-2xl bg-chart-4/10">
            <Clock className="h-8 w-8 text-chart-4" />
          </div>

          {/* Content */}
          <h1 className="text-2xl font-bold tracking-tight text-foreground">
            {t('sessionExpired.title')}
          </h1>
          <p className="mt-2 text-sm text-muted-foreground">
            {t('sessionExpired.desc1')}
          </p>
          <p className="mt-1 text-sm text-muted-foreground">
            {t('sessionExpired.desc2')}
          </p>

          {/* Info box */}
          <div className="mt-6 rounded-xl bg-muted/50 px-4 py-3">
            <p className="text-xs text-muted-foreground">
              {t('sessionExpired.info1')}
              <br />
              {t('sessionExpired.info2')}
            </p>
          </div>

          {/* Actions */}
          <div className="mt-6 flex flex-col gap-3">
            <Button
              onClick={() => router.push('/')}
              className="h-11 w-full font-medium"
            >
              <LogIn className="mr-2 h-4 w-4" />
              {t('sessionExpired.signInAgain')}
            </Button>
            <Button
              variant="ghost"
              onClick={() => router.push('/')}
              className="h-10 w-full text-muted-foreground"
            >
              <Home className="mr-2 h-4 w-4" />
              {t('sessionExpired.backHome')}
            </Button>
          </div>
        </div>
      </div>
    </div>
  )
}
