'use client'

import { Suspense, useEffect, useRef, useState } from 'react'
import { useSearchParams } from 'next/navigation'
import { AssetFields } from '@/components/asset-fields'
import { ValidatedForm } from '@/components/ui/validated-form'
import { AssetMetadata } from '@/lib/types'
import { AppShell } from '@/components/app-shell'
import { SourceCard } from '@/components/sources/source-card'
import { SourceCatalog } from '@/components/sources/source-catalog'
import { ImportPanel } from '@/components/sources/import-panel'
import { ManualNodesPanel } from '@/components/sources/manual-nodes-panel'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { api, ApiError } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { Source } from '@/lib/types'
import { toast } from 'sonner'
import { cn } from '@/lib/utils'
import { Plus, RefreshCw, Rss, Upload, Database, Loader2 } from 'lucide-react'
import { useI18n } from '@/lib/i18n'
import { useAuth } from '@/lib/auth-context'
import { requestNavigation, useUnsavedChanges } from '@/lib/navigation-guard'

export default function SourcesPage() {
  return (
    <Suspense
      fallback={
        <div className="flex min-h-screen items-center justify-center bg-background">
          <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
        </div>
      }
    >
      <SourcesPageInner />
    </Suspense>
  )
}

function SourcesPageInner() {
  const { role } = useAuth()
  const canEdit = role === 'admin' || role === 'operator'
  const searchParams = useSearchParams()
  const defaultTab = searchParams.get('tab') || 'subscriptions'
  const { t } = useI18n()

  const [activeTab, setActiveTab] = useState(defaultTab)
  useEffect(() => {
    setActiveTab(['subscriptions', 'manual', 'import'].includes(defaultTab) ? defaultTab : 'subscriptions')
  }, [defaultTab])
  const [isAddDialogOpen, setIsAddDialogOpen] = useState(false)
  const [editingSource, setEditingSource] = useState<Source | null>(null)
  const [isRefreshingAll, setIsRefreshingAll] = useState(false)
  const [isSaving, setIsSaving] = useState(false)

  const sourcesFetch = useFetch<Source[]>(() => api.sources.list(), [], { pollMs: 15000 })
  const sources = sourcesFetch.data || []

  // Form state
  const [formData, setFormData] = useState({
    name: '',
    url: '',
    refreshInterval: 'global',
    format: 'auto',
    enabled: true,
    scheme: 'default',
    timeout: '0',
    extractRegex: '',
    asset: {} as AssetMetadata,
  })
  const [formErrors, setFormErrors] = useState<Record<string, string>>({})
  const initialDraft = useRef('')
  const saving = useRef(false)
  useUnsavedChanges(isAddDialogOpen && (isSaving || JSON.stringify(formData) !== initialDraft.current))
  const setDraft = (draft: typeof formData) => { initialDraft.current = JSON.stringify(draft); setFormData(draft) }
  const closeEditor = () => { if (!saving.current) requestNavigation(() => setIsAddDialogOpen(false)) }

  const activeSources = sources.filter((s) => s.status === 'active').length
  const totalNodes = sources.reduce((acc, s) => acc + (s.nodeCount || 0), 0)
  const errorSources = sources.filter((s) => s.status === 'error').length

  const validateForm = (): boolean => {
    const errors: Record<string, string> = {}

    if (!formData.name.trim()) {
      errors.name = t('sources.nameRequired')
    }

    if (!formData.url.trim()) {
      errors.url = t('sources.urlRequired')
    } else {
      try {
        const url = new URL(formData.url)
        if (url.protocol !== 'http:' && url.protocol !== 'https:') {
          errors.url = t('sources.urlInvalid')
        }
      } catch {
        errors.url = t('sources.urlInvalid')
      }
    }

    const timeout = Number(formData.timeout)
    if (!formData.timeout.trim() || !Number.isSafeInteger(timeout) || timeout < 0) {
      errors.timeout = t('sources.timeoutInvalid')
    }
    setFormErrors(errors)
    return Object.keys(errors).length === 0
  }

  const handleRefreshAll = async () => {
    setIsRefreshingAll(true)
    try {
      await api.sources.refreshAll()
      toast.success(t('sources.refreshAllStarted'), {
        description: t('sources.refreshAllDesc', { count: activeSources }),
      })
      sourcesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('sources.refreshFailed')
      toast.error(t('sources.refreshFailed'), { description: msg })
    } finally {
      setIsRefreshingAll(false)
    }
  }

  const openAddDialog = () => {
    setEditingSource(null)
    setDraft({
      name: '',
      url: '',
      refreshInterval: 'global',
      format: 'auto',
      enabled: true,
      scheme: 'default',
      timeout: '0',
      extractRegex: '',
      asset: {} as AssetMetadata,
    })
    setFormErrors({})
    setIsAddDialogOpen(true)
  }

  const openEditDialog = (source: Source) => {
    setEditingSource(source)
    setDraft({
      name: source.name,
      url: source.url,
      refreshInterval: source.refreshInterval || 'global',
      format: source.format || 'auto',
      enabled: source.enabled ?? source.status === 'active',
      scheme: source.scheme || 'default',
      timeout: String(source.timeout_s ?? 0),
      extractRegex: source.extractRegex ?? '',
      asset: source.asset ?? {},
    })
    setFormErrors({})
    setIsAddDialogOpen(true)
  }

  const handleSave = async () => {
    if (!canEdit || saving.current) return
    if (!validateForm()) return

    saving.current = true
    setIsSaving(true)
    try {
      if (editingSource) {
        await api.sources.update(editingSource.id, {
          name: formData.name,
          url: formData.url,
          format: formData.format,
          refreshInterval: formData.refreshInterval === 'global' ? '' : formData.refreshInterval,
          enabled: formData.enabled,
          scheme: formData.scheme === 'default' ? '' : formData.scheme,
          timeout_s: Number(formData.timeout),
          extractRegex: formData.extractRegex,
          asset: formData.asset,
        })
        toast.success(t('sources.updatedTitle'), {
          description: t('sources.updatedDesc', { name: formData.name }),
        })
      } else {
        await api.sources.create({
          name: formData.name,
          url: formData.url,
          format: formData.format,
          refreshInterval: formData.refreshInterval === 'global' ? '' : formData.refreshInterval,
          enabled: formData.enabled,
          scheme: formData.scheme === 'default' ? '' : formData.scheme,
          timeout_s: Number(formData.timeout),
          extractRegex: formData.extractRegex,
          asset: formData.asset,
        })
        toast.success(t('sources.addedTitle'), {
          description: t('sources.addedDesc', { name: formData.name }),
        })
      }
      setIsAddDialogOpen(false)
      sourcesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('sources.saveFailed')
      toast.error(t('sources.saveFailed'), { description: msg })
    } finally {
      saving.current = false
      setIsSaving(false)
    }
  }

  const handleDeleteSource = (_sourceId: string) => {
    sourcesFetch.refresh()
  }

  return (
    <AppShell title={t('nav.sources')} subtitle={t('sources.subtitle')}>
      <div className="space-y-6 animate-fade-in">
        {canEdit && <SourceCatalog sources={sources} onAdded={() => { void sourcesFetch.refresh() }} disabled={sourcesFetch.loading || !!sourcesFetch.error} />}
        {/* Summary Card */}
        <div className="rounded-2xl border border-border bg-card p-6">
          <div className="flex flex-wrap items-center justify-between gap-4">
            <div className="grid grid-cols-2 gap-x-8 gap-y-4 sm:flex sm:items-center">
              <div>
                <p className="text-sm text-muted-foreground">{t('sources.totalSources')}</p>
                <p className="mt-1 text-2xl font-semibold text-foreground">
                  {sourcesFetch.loading ? '…' : sources.length}
                </p>
              </div>
              <div className="hidden h-10 w-px bg-border sm:block" />
              <div>
                <p className="text-sm text-muted-foreground">{t('sources.active')}</p>
                <p className="mt-1 text-2xl font-semibold text-status-healthy">
                  {activeSources}
                </p>
              </div>
              <div className="hidden h-10 w-px bg-border sm:block" />
              <div>
                <p className="text-sm text-muted-foreground">{t('sources.totalNodes')}</p>
                <p className="mt-1 text-2xl font-semibold text-foreground">
                  {totalNodes}
                </p>
              </div>
              <div className="hidden h-10 w-px bg-border sm:block" />
              <div>
                <p className="text-sm text-muted-foreground">{t('sources.errors')}</p>
                <p className="mt-1 text-2xl font-semibold text-status-unavailable">
                  {errorSources}
                </p>
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                className="gap-2"
                onClick={handleRefreshAll}
                disabled={!canEdit || isRefreshingAll}
              >
                <RefreshCw className={cn('h-4 w-4', isRefreshingAll && 'animate-spin')} />
                {isRefreshingAll ? t('sources.refreshing') : t('sources.refreshAll')}
              </Button>
              <Button className="gap-2" onClick={openAddDialog} disabled={!canEdit}>
                <Plus className="h-4 w-4" />
                {t('sources.addSource')}
              </Button>
            </div>
          </div>
        </div>

        {/* Tabs */}
        <Tabs value={activeTab} onValueChange={setActiveTab}>
          <TabsList className="grid w-full max-w-[400px] grid-cols-3 [&_svg]:hidden sm:[&_svg]:block">
            <TabsTrigger value="subscriptions" className="gap-2">
              <Rss className="h-4 w-4" />
              {t('sources.tabSubscriptions')}
            </TabsTrigger>
            <TabsTrigger value="import" className="gap-2">
              <Upload className="h-4 w-4" />
              {t('sources.tabImport')}
            </TabsTrigger>
            <TabsTrigger value="manual" className="gap-2">
              <Database className="h-4 w-4" />
              {t('sources.tabManual')}
            </TabsTrigger>
          </TabsList>

          {/* Subscriptions Tab */}
          <TabsContent value="subscriptions" className="mt-6">
            {sourcesFetch.error ? (
              <div role="alert" className="rounded-xl border border-destructive/30 p-4 text-sm text-destructive">
                {t('common.loadFailed')}: {sourcesFetch.error}
                <Button variant="outline" className="ml-3" onClick={() => sourcesFetch.refresh()}>{t('common.retry')}</Button>
              </div>
            ) : sourcesFetch.loading ? (
              <div className="flex items-center justify-center rounded-2xl border border-border bg-card py-16">
                <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
              </div>
            ) : sources.length === 0 ? (
              <div className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-border py-16 text-center">
                <p className="text-sm font-medium text-foreground">{t('sources.emptyTitle')}</p>
                <p className="mt-1 text-sm text-muted-foreground">{t('sources.emptyDesc')}</p>
                <Button variant="outline" size="sm" className="mt-4" onClick={openAddDialog} disabled={!canEdit}>
                  {t('sources.addSource')}
                </Button>
              </div>
            ) : (
              <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
                {sources.map((source) => (
                  <SourceCard
                    readOnly={!canEdit}
                    key={source.id}
                    source={source}
                    onEdit={openEditDialog}
                    onDelete={handleDeleteSource}
                    onChanged={() => sourcesFetch.refresh()}
                  />
                ))}
              </div>
            )}
          </TabsContent>

          {/* Import Tab */}
          <TabsContent value="import" className="mt-6">
            <ImportPanel readOnly={!canEdit} />
          </TabsContent>

          {/* Manual Tab */}
          <TabsContent value="manual" className="mt-6">
            <ManualNodesPanel readOnly={!canEdit} />
          </TabsContent>
        </Tabs>
      </div>

      {/* Add/Edit Source Dialog */}
      <Dialog open={isAddDialogOpen} onOpenChange={open => { if (!open) closeEditor() }}>
        <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-[500px]">
          <DialogHeader>
            <DialogTitle>{editingSource ? t('sources.editTitle') : t('sources.addNewTitle')}</DialogTitle>
            <DialogDescription>
              {editingSource
                ? t('sources.editDesc')
                : t('sources.addNewDesc')
              }
            </DialogDescription>
          </DialogHeader>
          <ValidatedForm onSubmit={event => { event.preventDefault(); void handleSave() }}>
          <fieldset disabled={isSaving}>
          <div className="space-y-4 py-4">
            <div className="space-y-2">
              <label htmlFor="source-name" className="text-sm font-medium text-foreground">
                {t('common.name')} <span className="text-destructive">*</span>
              </label>
              <Input
                id="source-name"
                placeholder={t('sources.namePlaceholder')}
                value={formData.name}
                onChange={(e) => {
                  setFormData((prev) => ({ ...prev, name: e.target.value }))
                  if (formErrors.name) setFormErrors((prev) => ({ ...prev, name: '' }))
                }}
                className={cn(formErrors.name && 'border-destructive')}
              />
              {formErrors.name && (
                <p className="text-xs text-destructive">{formErrors.name}</p>
              )}
            </div>
            <div className="space-y-2">
              <label htmlFor="source-url" className="text-sm font-medium text-foreground">
                {t('sources.urlLabel')} <span className="text-destructive">*</span>
              </label>
              <Input
                id="source-url"
                placeholder="https://example.com/subscribe?token=xxx"
                value={formData.url}
                onChange={(e) => {
                  setFormData((prev) => ({ ...prev, url: e.target.value }))
                  if (formErrors.url) setFormErrors((prev) => ({ ...prev, url: '' }))
                }}
                className={cn(formErrors.url && 'border-destructive')}
              />
              {formErrors.url && (
                <p className="text-xs text-destructive">{formErrors.url}</p>
              )}
            </div>
            <div className="space-y-2">
              <label htmlFor="source-extract" className="text-sm font-medium">{t('sourceYield.extract')}</label>
              <Input id="source-extract" value={formData.extractRegex} maxLength={2048} onChange={e => setFormData(prev => ({ ...prev, extractRegex: e.target.value }))} />
              <p className="text-sm text-muted-foreground">{t('sourceYield.extractHint')}</p>
            </div>
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div className="space-y-2">
                <label htmlFor="source-refresh-interval" className="text-sm font-medium text-foreground">
                  {t('sources.refreshInterval')}
                </label>
                <Select
                  value={formData.refreshInterval}
                  onValueChange={(v) => setFormData((prev) => ({ ...prev, refreshInterval: v }))}
                >
                  <SelectTrigger id="source-refresh-interval">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="global">{t('sources.followGlobal')}</SelectItem>
                    {formData.refreshInterval !== 'global' && !['1h', '3h', '6h', '12h', '24h'].includes(formData.refreshInterval) && (
                      <SelectItem value={formData.refreshInterval}>{formData.refreshInterval}</SelectItem>
                    )}
                    <SelectItem value="1h">{t('sources.everyNHours', { n: 1 })}</SelectItem>
                    <SelectItem value="3h">{t('sources.everyNHours', { n: 3 })}</SelectItem>
                    <SelectItem value="6h">{t('sources.everyNHours', { n: 6 })}</SelectItem>
                    <SelectItem value="12h">{t('sources.everyNHours', { n: 12 })}</SelectItem>
                    <SelectItem value="24h">{t('sources.everyNHours', { n: 24 })}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-2">
                <label className="text-sm font-medium text-foreground">{t('sources.format')}</label>
                <Select
                  value={formData.format}
                  onValueChange={(v) => setFormData((prev) => ({ ...prev, format: v }))}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="auto">{t('sources.formatAuto')}</SelectItem>
                    <SelectItem value="base64">Base64</SelectItem>
                    <SelectItem value="clash">{t('sources.formatClash')}</SelectItem>
                    <SelectItem value="json">JSON</SelectItem>
                    <SelectItem value="raw">{t('importPanel.formatRaw')}</SelectItem>
                    {formData.format !== 'raw' && !['auto', 'base64', 'clash', 'json'].includes(formData.format) && (
                      <SelectItem value={formData.format}>{formData.format}</SelectItem>
                    )}
                  </SelectContent>
                </Select>
              </div>
            </div>
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div className="space-y-2">
                <label htmlFor="source-scheme" className="text-sm font-medium">{t('sources.defaultScheme')}</label>
                <Select value={formData.scheme} onValueChange={(scheme) => setFormData((prev) => ({ ...prev, scheme }))}>
                  <SelectTrigger id="source-scheme"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="default">{t('sources.schemeDefault')}</SelectItem>
                    {['http', 'https', 'socks4', 'socks5'].map((scheme) => <SelectItem key={scheme} value={scheme}>{scheme.toUpperCase()}</SelectItem>)}
                    {!['default', 'http', 'https', 'socks4', 'socks5'].includes(formData.scheme) && <SelectItem value={formData.scheme}>{formData.scheme}</SelectItem>}
                  </SelectContent>
                </Select>
                <p className="text-xs text-muted-foreground">{t('sources.defaultSchemeHint')}</p>
              </div>
              <div className="space-y-2">
                <label htmlFor="source-timeout" className="text-sm font-medium">{t('sources.fetchTimeout')}</label>
                <Input id="source-timeout" type="number" min="0" step="1" value={formData.timeout}
                  onChange={(e) => setFormData((prev) => ({ ...prev, timeout: e.target.value }))}
                  aria-invalid={!!formErrors.timeout} aria-describedby={formErrors.timeout ? 'source-timeout-error' : 'source-timeout-hint'} />
                {formErrors.timeout && <p id="source-timeout-error" className="text-xs text-destructive">{formErrors.timeout}</p>}
                <p id="source-timeout-hint" className="text-xs text-muted-foreground">{t('sources.fetchTimeoutHint')}</p>
              </div>
            </div>
            <div className="flex items-center justify-between rounded-lg border border-border p-4">
              <div>
                <p className="text-sm font-medium text-foreground">{t('common.enable')}</p>
                <p className="text-xs text-muted-foreground">
                  {t('sources.enabledHint')}
                </p>
              </div>
              <Switch
                checked={formData.enabled}
                onCheckedChange={(v) => setFormData((prev) => ({ ...prev, enabled: v }))}
              />
            </div>
          </div>
          <AssetFields value={formData.asset} onChange={asset => setFormData(current => ({ ...current, asset }))} disabled={isSaving} />
          <DialogFooter>
            <Button variant="outline" onClick={closeEditor} disabled={isSaving}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" disabled={isSaving}>
              {isSaving ? (
                <>
                  <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                  {editingSource ? t('sources.saving') : t('sources.adding')}
                </>
              ) : (
                editingSource ? t('sources.saveChanges') : t('sources.addSource')
              )}
            </Button>
          </DialogFooter>
          </fieldset>
          </ValidatedForm>
        </DialogContent>
      </Dialog>
    </AppShell>
  )
}
