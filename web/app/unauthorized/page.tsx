'use client'

import { Suspense } from 'react'
import { useRouter, useSearchParams } from 'next/navigation'
import { Button } from '@/components/ui/button'
import { ShieldX, ArrowLeft, LogIn } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

function UnauthorizedContent() {
  const router = useRouter()
  const searchParams = useSearchParams()
  const { t } = useI18n()
  const from = searchParams.get('from') || '/dashboard'

  return (
    <div className="relative flex min-h-screen items-center justify-center overflow-hidden bg-background">
      {/* Background effects */}
      <div className="pointer-events-none absolute inset-0">
        <div className="absolute left-1/4 top-1/4 h-[500px] w-[500px] -translate-x-1/2 -translate-y-1/2 rounded-full bg-destructive/5 blur-3xl" />
        <div className="absolute bottom-1/4 right-1/4 h-[400px] w-[400px] translate-x-1/2 translate-y/1/2 rounded-full bg-muted/20 blur-3xl" />
      </div>

      <div className="relative z-10 w-full max-w-[420px] px-4">
        <div className="animate-slide-up rounded-3xl border border-border bg-card/80 p-8 shadow-2xl backdrop-blur-xl text-center">
          {/* Icon */}
          <div className="mx-auto mb-6 flex h-16 w-16 items-center justify-center rounded-2xl bg-destructive/10">
            <ShieldX className="h-8 w-8 text-destructive" />
          </div>

          {/* Content */}
          <h1 className="text-2xl font-bold tracking-tight text-foreground">
            {t('unauthorized.title')}
          </h1>
          <p className="mt-2 text-sm text-muted-foreground">
            {t('unauthorized.desc')}
          </p>

          {/* Attempted path */}
          <div className="mt-6 rounded-xl bg-muted/50 px-4 py-3">
            <p className="text-xs text-muted-foreground">{t('unauthorized.attempted')}</p>
            <p className="mt-1 font-mono text-sm text-foreground">{from}</p>
          </div>

          {/* Actions */}
          <div className="mt-6 flex flex-col gap-3">
            <Button
              onClick={() => router.push('/')}
              className="h-11 w-full font-medium"
            >
              <LogIn className="mr-2 h-4 w-4" />
              {t('unauthorized.signIn')}
            </Button>
            <Button
              variant="ghost"
              onClick={() => router.back()}
              className="h-10 w-full text-muted-foreground"
            >
              <ArrowLeft className="mr-2 h-4 w-4" />
              {t('unauthorized.goBack')}
            </Button>
          </div>
        </div>
      </div>
    </div>
  )
}

export default function UnauthorizedPage() {
  return (
    <Suspense fallback={null}>
      <UnauthorizedContent />
    </Suspense>
  )
}
