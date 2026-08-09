'use client'

import { useState } from 'react'
import { AppShell } from '@/components/app-shell'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Badge } from '@/components/ui/badge'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import { useFetch } from '@/hooks/use-fetch'
import { api } from '@/lib/api'
import { SubMeta } from '@/lib/types'
import { toast } from 'sonner'
import {
  Copy,
  Download,
  RefreshCw,
  Rss,
  FileCode,
  CheckCircle,
  Loader2,
  ExternalLink,
} from 'lucide-react'
import { useI18n } from '@/lib/i18n'

export default function SubscriptionsPage() {
  const [copied, setCopied] = useState<string | null>(null)
  const { t } = useI18n()

  const meta = useFetch<SubMeta>(() => api.sub.meta(), [])

  const copy = async (text: string, key: string) => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(key)
      toast.success(t('subscriptions.copied'))
      setTimeout(() => setCopied(null), 1500)
    } catch {
      toast.error(t('subscriptions.copyFailed'))
    }
  }

  const download = (url: string, filename: string) => {
    const a = document.createElement('a')
    a.href = url
    a.download = filename
    a.rel = 'noopener'
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
  }

  const clashUrl = meta.data?.clashUrl ?? '/api/sub?format=clash'
  const plainUrl = meta.data?.plainUrl ?? '/api/sub?format=plain'

  return (
    <AppShell title={t('nav.subscriptions')} subtitle={t('subscriptions.subtitle')}>
      <div className="space-y-6 animate-fade-in">
        {/* Clash subscription */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center justify-between border-b border-border pb-4">
            <div className="flex items-center gap-3">
              <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-primary/10">
                <FileCode className="h-5 w-5 text-primary" />
              </div>
              <div>
                <CardTitle className="text-sm font-semibold text-foreground">
                  {t('subscriptions.clashTitle')}
                </CardTitle>
                <p className="text-xs text-muted-foreground">
                  {t('subscriptions.clashDesc')}
                </p>
              </div>
            </div>
            <Button
              variant="ghost"
              size="sm"
              className="h-8 gap-2"
              onClick={() => meta.refresh()}
              disabled={meta.loading}
            >
              {meta.loading ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <RefreshCw className="h-4 w-4" />
              )}
              {t('common.refresh')}
            </Button>
          </CardHeader>
          <CardContent className="p-5 space-y-4">
            {meta.loading && !meta.data ? (
              <Skeleton className="h-10 w-full" />
            ) : meta.error ? (
              <p className="text-sm text-destructive">
                {t('subscriptions.loadFailed')}: {meta.error}
              </p>
            ) : (
              <div className="flex items-center gap-2">
                <Input
                  readOnly
                  value={clashUrl}
                  className="font-mono text-xs"
                  onFocus={(e) => e.target.select()}
                />
                <Button
                  variant="outline"
                  size="sm"
                  className="gap-2"
                  onClick={() => copy(clashUrl, 'clash')}
                >
                  {copied === 'clash' ? (
                    <CheckCircle className="h-4 w-4 text-status-healthy" />
                  ) : (
                    <Copy className="h-4 w-4" />
                  )}
                  {t('common.copy')}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  className="gap-2"
                  onClick={() => download(clashUrl, 'astroxy-clash.yaml')}
                >
                  <Download className="h-4 w-4" />
                  {t('common.download')}
                </Button>
              </div>
            )}
          </CardContent>
        </Card>

        {/* Plain subscription */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="flex flex-row items-center gap-3 border-b border-border pb-4">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-chart-2/10">
              <Rss className="h-5 w-5 text-chart-2" />
            </div>
            <div>
              <CardTitle className="text-sm font-semibold text-foreground">
                {t('subscriptions.plainTitle')}
              </CardTitle>
              <p className="text-xs text-muted-foreground">
                {t('subscriptions.plainDesc')}
              </p>
            </div>
          </CardHeader>
          <CardContent className="p-5">
            <div className="flex items-center gap-2">
              <Input
                readOnly
                value={plainUrl}
                className="font-mono text-xs"
                onFocus={(e) => e.target.select()}
              />
              <Button
                variant="outline"
                size="sm"
                className="gap-2"
                onClick={() => copy(plainUrl, 'plain')}
              >
                {copied === 'plain' ? (
                  <CheckCircle className="h-4 w-4 text-status-healthy" />
                ) : (
                  <Copy className="h-4 w-4" />
                )}
                {t('common.copy')}
              </Button>
              <Button
                variant="outline"
                size="sm"
                className="gap-2"
                onClick={() => download(plainUrl, 'astroxy-plain.txt')}
              >
                <Download className="h-4 w-4" />
                {t('common.download')}
              </Button>
            </div>
          </CardContent>
        </Card>

        {/* Generated groups preview */}
        <Card className="rounded-2xl border-border bg-card">
          <CardHeader className="border-b border-border pb-4">
            <CardTitle className="text-sm font-semibold text-foreground">
              {t('subscriptions.groupsTitle')}
            </CardTitle>
            <p className="text-xs text-muted-foreground">
              {t('subscriptions.groupsDesc')}
            </p>
          </CardHeader>
          <CardContent className="p-5">
            {meta.loading && !meta.data ? (
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
                {Array.from({ length: 8 }).map((_, i) => (
                  <Skeleton key={i} className="h-16 w-full" />
                ))}
              </div>
            ) : meta.data?.groups?.length ? (
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
                {meta.data.groups.map((g) => (
                  <div
                    key={g.name}
                    className="flex items-center justify-between rounded-xl border border-border bg-muted/30 p-3"
                  >
                    <div className="min-w-0">
                      <p className="truncate text-sm font-medium text-foreground">
                        {g.name}
                      </p>
                      <p className="text-[10px] uppercase text-muted-foreground">
                        {g.type || 'group'}
                      </p>
                    </div>
                    <Badge variant="secondary" className="ml-2 shrink-0">
                      {g.count}
                    </Badge>
                  </div>
                ))}
              </div>
            ) : (
              <div className="flex flex-col items-center justify-center py-10 text-center">
                <ExternalLink className="h-8 w-8 text-muted-foreground" />
                <p className="mt-3 text-sm font-medium text-foreground">
                  {t('subscriptions.noGroupsTitle')}
                </p>
                <p className="mt-1 text-xs text-muted-foreground">
                  {t('subscriptions.noGroupsDesc')}
                </p>
              </div>
            )}
          </CardContent>
        </Card>
      </div>
    </AppShell>
  )
}
