'use client'

import { Suspense, useState } from 'react'
import { useSearchParams } from 'next/navigation'
import { AppShell } from '@/components/app-shell'
import { SourceCard } from '@/components/sources/source-card'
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
  const searchParams = useSearchParams()
  const defaultTab = searchParams.get('tab') || 'subscriptions'

  const [activeTab, setActiveTab] = useState(defaultTab)
  const [isAddDialogOpen, setIsAddDialogOpen] = useState(false)
  const [editingSource, setEditingSource] = useState<Source | null>(null)
  const [isRefreshingAll, setIsRefreshingAll] = useState(false)
  const [isSaving, setIsSaving] = useState(false)

  const sourcesFetch = useFetch<Source[]>(() => api.sources.list(), [])
  const sources = sourcesFetch.data || []

  // Form state
  const [formData, setFormData] = useState({
    name: '',
    url: '',
    refreshInterval: '6h',
    format: 'auto',
    enabled: true,
  })
  const [formErrors, setFormErrors] = useState<Record<string, string>>({})

  const activeSources = sources.filter((s) => s.status === 'active').length
  const totalNodes = sources.reduce((acc, s) => acc + (s.nodeCount || 0), 0)
  const errorSources = sources.filter((s) => s.status === 'error').length

  const validateForm = (): boolean => {
    const errors: Record<string, string> = {}

    if (!formData.name.trim()) {
      errors.name = 'Name is required'
    }

    if (!formData.url.trim()) {
      errors.url = 'URL is required'
    } else {
      try {
        new URL(formData.url)
      } catch {
        errors.url = 'Invalid URL format'
      }
    }

    setFormErrors(errors)
    return Object.keys(errors).length === 0
  }

  const handleRefreshAll = async () => {
    setIsRefreshingAll(true)
    try {
      await api.sources.refreshAll()
      toast.success('All sources refresh started', {
        description: `${activeSources} active sources updating`,
      })
      sourcesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Refresh failed'
      toast.error('Refresh failed', { description: msg })
    } finally {
      setIsRefreshingAll(false)
    }
  }

  const openAddDialog = () => {
    setEditingSource(null)
    setFormData({
      name: '',
      url: '',
      refreshInterval: '6h',
      format: 'auto',
      enabled: true,
    })
    setFormErrors({})
    setIsAddDialogOpen(true)
  }

  const openEditDialog = (source: Source) => {
    setEditingSource(source)
    setFormData({
      name: source.name,
      url: source.url,
      refreshInterval: source.refreshInterval || '6h',
      format: source.format || 'auto',
      enabled: source.enabled ?? source.status === 'active',
    })
    setFormErrors({})
    setIsAddDialogOpen(true)
  }

  const handleSave = async () => {
    if (!validateForm()) return

    setIsSaving(true)
    try {
      if (editingSource) {
        await api.sources.update(editingSource.id, {
          name: formData.name,
          url: formData.url,
          format: formData.format,
          refreshInterval: formData.refreshInterval,
          enabled: formData.enabled,
        })
        toast.success('Source updated', {
          description: `${formData.name} has been updated`,
        })
      } else {
        await api.sources.create({
          name: formData.name,
          url: formData.url,
          format: formData.format,
          refreshInterval: formData.refreshInterval,
          enabled: formData.enabled,
        })
        toast.success('Source added', {
          description: `${formData.name} has been added and will refresh shortly`,
        })
      }
      setIsAddDialogOpen(false)
      sourcesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Save failed'
      toast.error('Save failed', { description: msg })
    } finally {
      setIsSaving(false)
    }
  }

  const handleDeleteSource = (_sourceId: string) => {
    sourcesFetch.refresh()
  }

  return (
    <AppShell title="Sources" subtitle="Manage your node sources">
      <div className="space-y-6 animate-fade-in">
        {/* Summary Card */}
        <div className="rounded-2xl border border-border bg-card p-6">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-8">
              <div>
                <p className="text-sm text-muted-foreground">Total Sources</p>
                <p className="mt-1 text-2xl font-semibold text-foreground">
                  {sourcesFetch.loading ? '…' : sources.length}
                </p>
              </div>
              <div className="h-10 w-px bg-border" />
              <div>
                <p className="text-sm text-muted-foreground">Active</p>
                <p className="mt-1 text-2xl font-semibold text-status-healthy">
                  {activeSources}
                </p>
              </div>
              <div className="h-10 w-px bg-border" />
              <div>
                <p className="text-sm text-muted-foreground">Total Nodes</p>
                <p className="mt-1 text-2xl font-semibold text-foreground">
                  {totalNodes}
                </p>
              </div>
              <div className="h-10 w-px bg-border" />
              <div>
                <p className="text-sm text-muted-foreground">Errors</p>
                <p className="mt-1 text-2xl font-semibold text-status-unavailable">
                  {errorSources}
                </p>
              </div>
            </div>
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                className="gap-2"
                onClick={handleRefreshAll}
                disabled={isRefreshingAll}
              >
                <RefreshCw className={cn('h-4 w-4', isRefreshingAll && 'animate-spin')} />
                {isRefreshingAll ? 'Refreshing...' : 'Refresh All'}
              </Button>
              <Button className="gap-2" onClick={openAddDialog}>
                <Plus className="h-4 w-4" />
                Add Source
              </Button>
            </div>
          </div>
        </div>

        {/* Tabs */}
        <Tabs value={activeTab} onValueChange={setActiveTab}>
          <TabsList className="grid w-[400px] grid-cols-3">
            <TabsTrigger value="subscriptions" className="gap-2">
              <Rss className="h-4 w-4" />
              Subscriptions
            </TabsTrigger>
            <TabsTrigger value="import" className="gap-2">
              <Upload className="h-4 w-4" />
              Import
            </TabsTrigger>
            <TabsTrigger value="manual" className="gap-2">
              <Database className="h-4 w-4" />
              Manual
            </TabsTrigger>
          </TabsList>

          {/* Subscriptions Tab */}
          <TabsContent value="subscriptions" className="mt-6">
            {sourcesFetch.loading ? (
              <div className="flex items-center justify-center rounded-2xl border border-border bg-card py-16">
                <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
              </div>
            ) : sources.length === 0 ? (
              <div className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-border py-16 text-center">
                <p className="text-sm font-medium text-foreground">No sources yet</p>
                <p className="mt-1 text-sm text-muted-foreground">Add a subscription to get started</p>
                <Button variant="outline" size="sm" className="mt-4" onClick={openAddDialog}>
                  Add Source
                </Button>
              </div>
            ) : (
              <div className="grid grid-cols-2 gap-4">
                {sources.map((source) => (
                  <SourceCard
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
            <ImportPanel />
          </TabsContent>

          {/* Manual Tab */}
          <TabsContent value="manual" className="mt-6">
            <ManualNodesPanel />
          </TabsContent>
        </Tabs>
      </div>

      {/* Add/Edit Source Dialog */}
      <Dialog open={isAddDialogOpen} onOpenChange={setIsAddDialogOpen}>
        <DialogContent className="sm:max-w-[500px]">
          <DialogHeader>
            <DialogTitle>{editingSource ? 'Edit Source' : 'Add New Source'}</DialogTitle>
            <DialogDescription>
              {editingSource
                ? 'Update your subscription source settings.'
                : 'Add a subscription URL to automatically fetch and update proxy nodes.'
              }
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-4 py-4">
            <div className="space-y-2">
              <label className="text-sm font-medium text-foreground">
                Name <span className="text-destructive">*</span>
              </label>
              <Input
                placeholder="My Premium Subscription"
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
              <label className="text-sm font-medium text-foreground">
                Subscription URL <span className="text-destructive">*</span>
              </label>
              <Input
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
            <div className="grid grid-cols-2 gap-4">
              <div className="space-y-2">
                <label className="text-sm font-medium text-foreground">
                  Refresh Interval
                </label>
                <Select
                  value={formData.refreshInterval}
                  onValueChange={(v) => setFormData((prev) => ({ ...prev, refreshInterval: v }))}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="1h">Every 1 hour</SelectItem>
                    <SelectItem value="3h">Every 3 hours</SelectItem>
                    <SelectItem value="6h">Every 6 hours</SelectItem>
                    <SelectItem value="12h">Every 12 hours</SelectItem>
                    <SelectItem value="24h">Every 24 hours</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-2">
                <label className="text-sm font-medium text-foreground">Format</label>
                <Select
                  value={formData.format}
                  onValueChange={(v) => setFormData((prev) => ({ ...prev, format: v }))}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="auto">Auto Detect</SelectItem>
                    <SelectItem value="base64">Base64</SelectItem>
                    <SelectItem value="clash">Clash YAML</SelectItem>
                    <SelectItem value="json">JSON</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
            <div className="flex items-center justify-between rounded-lg border border-border p-4">
              <div>
                <p className="text-sm font-medium text-foreground">Enabled</p>
                <p className="text-xs text-muted-foreground">
                  Automatically refresh this source
                </p>
              </div>
              <Switch
                checked={formData.enabled}
                onCheckedChange={(v) => setFormData((prev) => ({ ...prev, enabled: v }))}
              />
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setIsAddDialogOpen(false)} disabled={isSaving}>
              Cancel
            </Button>
            <Button onClick={handleSave} disabled={isSaving}>
              {isSaving ? (
                <>
                  <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                  {editingSource ? 'Saving...' : 'Adding...'}
                </>
              ) : (
                editingSource ? 'Save Changes' : 'Add Source'
              )}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </AppShell>
  )
}
