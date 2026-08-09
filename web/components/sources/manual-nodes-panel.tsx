'use client'

import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { cn } from '@/lib/utils'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from '@/components/ui/dialog'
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { toast } from 'sonner'
import { api, ApiError } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { ProxyNode } from '@/lib/types'
import { Plus, Trash2, Pencil, AlertTriangle, RefreshCw, X, Loader2 } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

interface ManualNode {
  id: string
  name: string
  protocol: string
  address: string
  port: number
  enabled: boolean
}

interface FormErrors {
  name?: string
  address?: string
  port?: string
  protocol?: string
}

export function ManualNodesPanel() {
  const { t } = useI18n()
  const [selectedNodes, setSelectedNodes] = useState<string[]>([])
  const [isDialogOpen, setIsDialogOpen] = useState(false)
  const [editingNode, setEditingNode] = useState<ManualNode | null>(null)
  const [showBanner, setShowBanner] = useState(false)
  const [isReloading, setIsReloading] = useState(false)
  const [deleteConfirm, setDeleteConfirm] = useState<string[] | null>(null)

  // Fetch manual nodes. Manual nodes are nodes whose source is "manual".
  const nodesFetch = useFetch<ProxyNode[]>(async () => {
    const res = await api.nodes.list({ size: 1000 })
    return (res.items || []).filter((n) => (n.source || '').toLowerCase() === 'manual')
  }, [])

  // Map ProxyNode -> the ManualNode row shape used by the form/table.
  const toManual = (n: ProxyNode): ManualNode => ({
    id: n.id,
    name: n.name,
    protocol: n.protocol,
    address: n.host || '',
    port: n.port || 0,
    enabled: n.status !== 'disabled',
  })

  const nodes = (nodesFetch.data || []).map(toManual)
  
  // Form state
  const [formData, setFormData] = useState({
    name: '',
    protocol: 'VMess',
    address: '',
    port: '',
  })
  const [formErrors, setFormErrors] = useState<FormErrors>({})
  const [isSaving, setIsSaving] = useState(false)

  const validateForm = (): boolean => {
    const errors: FormErrors = {}

    if (!formData.name.trim()) {
      errors.name = t('manualNodes.nameRequired')
    }

    if (!formData.address.trim()) {
      errors.address = t('manualNodes.addressRequired')
    } else if (!/^[\w.-]+$/.test(formData.address)) {
      errors.address = t('manualNodes.addressInvalid')
    }

    const port = parseInt(formData.port)
    if (!formData.port) {
      errors.port = t('manualNodes.portRequired')
    } else if (isNaN(port) || port < 1 || port > 65535) {
      errors.port = t('manualNodes.portRange')
    }

    if (!formData.protocol) {
      errors.protocol = t('manualNodes.protocolRequired')
    }

    setFormErrors(errors)
    return Object.keys(errors).length === 0
  }

  const handleSelectAll = () => {
    if (selectedNodes.length === nodes.length) {
      setSelectedNodes([])
    } else {
      setSelectedNodes(nodes.map((n) => n.id))
    }
  }

  const handleSelect = (id: string) => {
    setSelectedNodes((prev) =>
      prev.includes(id) ? prev.filter((n) => n !== id) : [...prev, id]
    )
  }

  const handleToggleEnabled = async (id: string) => {
    const node = nodes.find((n) => n.id === id)
    if (!node) return
    try {
      if (node.enabled) {
        await api.nodes.disable(id)
      } else {
        await api.nodes.enable(id)
      }
      nodesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('manualNodes.toggleFailed')
      toast.error(t('manualNodes.toggleFailed'), { description: msg })
    }
  }

  const handleDelete = async (ids: string[]) => {
    const count = ids.length
    try {
      await api.nodes.bulk(ids, 'remove')
      setSelectedNodes([])
      setDeleteConfirm(null)
      toast.success(count === 1 ? t('manualNodes.deletedOne', { count }) : t('manualNodes.deletedMany', { count }), {
        description: t('manualNodes.deletedDesc'),
      })
      nodesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('manualNodes.deleteFailed')
      toast.error(t('manualNodes.deleteFailed'), { description: msg })
      setDeleteConfirm(null)
    }
  }

  const handleReload = async () => {
    setIsReloading(true)
    try {
      await api.config.reload()
      setShowBanner(false)
      toast.success(t('manualNodes.reloadedTitle'), {
        description: t('manualNodes.reloadedDesc'),
      })
      nodesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('manualNodes.reloadFailed')
      toast.error(t('manualNodes.reloadFailed'), { description: msg })
    } finally {
      setIsReloading(false)
    }
  }

  const openAddDialog = () => {
    setEditingNode(null)
    setFormData({ name: '', protocol: 'VMess', address: '', port: '' })
    setFormErrors({})
    setIsDialogOpen(true)
  }

  const openEditDialog = (node: ManualNode) => {
    setEditingNode(node)
    setFormData({
      name: node.name,
      protocol: node.protocol,
      address: node.address,
      port: node.port.toString(),
    })
    setFormErrors({})
    setIsDialogOpen(true)
  }

  const handleSave = async () => {
    if (!validateForm()) return

    setIsSaving(true)
    try {
      if (editingNode) {
        await api.nodes.update(editingNode.id, {
          name: formData.name,
          protocol: formData.protocol as ProxyNode['protocol'],
          host: formData.address,
          port: parseInt(formData.port),
        })
        toast.success(t('manualNodes.updatedTitle'), {
          description: t('manualNodes.updatedDesc', { name: formData.name }),
        })
      } else {
        await api.nodes.create({
          name: formData.name,
          protocol: formData.protocol as ProxyNode['protocol'],
          host: formData.address,
          port: parseInt(formData.port),
        })
        toast.success(t('manualNodes.addedTitle'), {
          description: t('manualNodes.addedDesc', { name: formData.name }),
        })
      }
      setShowBanner(true)
      setIsDialogOpen(false)
      nodesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('manualNodes.saveFailed')
      toast.error(t('manualNodes.saveFailed'), { description: msg })
    } finally {
      setIsSaving(false)
    }
  }

  return (
    <div className="space-y-6">
      {/* Notice banner */}
      {showBanner && (
        <div className="flex items-start gap-3 rounded-2xl border border-status-pending/20 bg-status-pending/5 p-4 animate-fade-in">
          <AlertTriangle className="h-5 w-5 shrink-0 text-status-pending" />
          <div className="flex-1">
            <p className="text-sm font-medium text-status-pending">{t('manualNodes.reloadRequired')}</p>
            <p className="mt-1 text-xs text-muted-foreground">
              {t('manualNodes.reloadRequiredDesc')}
            </p>
          </div>
          <div className="flex items-center gap-2">
            <Button
              variant="ghost"
              size="icon"
              className="h-8 w-8"
              onClick={() => setShowBanner(false)}
            >
              <X className="h-4 w-4" />
            </Button>
            <Button
              variant="outline"
              size="sm"
              className="gap-2"
              onClick={handleReload}
              disabled={isReloading}
            >
              {isReloading ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <RefreshCw className="h-4 w-4" />
              )}
              {t('manualNodes.reloadPool')}
            </Button>
          </div>
        </div>
      )}

      {/* Header */}
      <div className="flex items-center justify-between">
        <div>
          <h3 className="text-sm font-medium text-foreground">{t('manualNodes.title')}</h3>
          <p className="mt-1 text-xs text-muted-foreground">
            {t('manualNodes.countSummary', { total: nodes.length, enabled: nodes.filter((n) => n.enabled).length })}
          </p>
        </div>
        <div className="flex items-center gap-2">
          {selectedNodes.length > 0 && (
            <Button
              variant="destructive"
              size="sm"
              className="gap-2"
              onClick={() => setDeleteConfirm(selectedNodes)}
            >
              <Trash2 className="h-4 w-4" />
              {t('manualNodes.deleteN', { count: selectedNodes.length })}
            </Button>
          )}
          <Button
            size="sm"
            className="gap-2"
            onClick={openAddDialog}
          >
            <Plus className="h-4 w-4" />
            {t('manualNodes.addNode')}
          </Button>
        </div>
      </div>

      {/* Table */}
      <div className="rounded-2xl border border-border bg-card overflow-hidden">
        <Table>
          <TableHeader>
            <TableRow className="bg-muted/30 hover:bg-muted/30">
              <TableHead className="w-[40px]">
                <Checkbox
                  checked={nodes.length > 0 && selectedNodes.length === nodes.length}
                  onCheckedChange={handleSelectAll}
                />
              </TableHead>
              <TableHead className="text-xs font-medium">{t('common.name')}</TableHead>
              <TableHead className="text-xs font-medium">{t('common.protocol')}</TableHead>
              <TableHead className="text-xs font-medium">{t('manualNodes.address')}</TableHead>
              <TableHead className="text-xs font-medium">{t('common.port')}</TableHead>
              <TableHead className="text-xs font-medium">{t('manualNodes.enabled')}</TableHead>
              <TableHead className="w-[80px]" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {nodes.map((node) => (
              <TableRow
                key={node.id}
                className={cn(selectedNodes.includes(node.id) && 'bg-primary/5')}
              >
                <TableCell>
                  <Checkbox
                    checked={selectedNodes.includes(node.id)}
                    onCheckedChange={() => handleSelect(node.id)}
                  />
                </TableCell>
                <TableCell>
                  <span className="text-sm font-medium text-foreground">{node.name}</span>
                </TableCell>
                <TableCell>
                  <span className="rounded bg-muted px-2 py-1 font-mono text-xs text-muted-foreground">
                    {node.protocol}
                  </span>
                </TableCell>
                <TableCell>
                  <span className="font-mono text-sm text-muted-foreground">
                    {node.address}
                  </span>
                </TableCell>
                <TableCell>
                  <span className="font-mono text-sm text-muted-foreground">
                    {node.port}
                  </span>
                </TableCell>
                <TableCell>
                  <Switch
                    checked={node.enabled}
                    onCheckedChange={() => handleToggleEnabled(node.id)}
                  />
                </TableCell>
                <TableCell>
                  <div className="flex items-center gap-1">
                    <Button
                      variant="ghost"
                      size="icon"
                      className="h-8 w-8"
                      onClick={() => openEditDialog(node)}
                    >
                      <Pencil className="h-4 w-4" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      className="h-8 w-8 text-destructive"
                      onClick={() => setDeleteConfirm([node.id])}
                    >
                      <Trash2 className="h-4 w-4" />
                    </Button>
                  </div>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>

        {nodesFetch.loading && (
          <div className="flex items-center justify-center py-12">
            <Loader2 className="h-5 w-5 animate-spin text-muted-foreground" />
          </div>
        )}

        {!nodesFetch.loading && nodes.length === 0 && (
          <div className="flex flex-col items-center justify-center py-12">
            <p className="text-sm text-muted-foreground">{t('manualNodes.empty')}</p>
            <Button
              variant="outline"
              size="sm"
              className="mt-4"
              onClick={openAddDialog}
            >
              {t('manualNodes.addFirst')}
            </Button>
          </div>
        )}
      </div>

      {/* Add/Edit Dialog */}
      <Dialog open={isDialogOpen} onOpenChange={setIsDialogOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{editingNode ? t('manualNodes.editTitle') : t('manualNodes.addTitle')}</DialogTitle>
            <DialogDescription>
              {editingNode ? t('manualNodes.editDesc') : t('manualNodes.addDesc')}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-4 py-4">
            <div className="space-y-2">
              <label className="text-sm font-medium text-foreground">
                {t('common.name')} <span className="text-destructive">*</span>
              </label>
              <Input
                placeholder={t('manualNodes.namePlaceholder')}
                value={formData.name}
                onChange={(e) => {
                  setFormData(prev => ({ ...prev, name: e.target.value }))
                  if (formErrors.name) setFormErrors(prev => ({ ...prev, name: undefined }))
                }}
                className={cn(formErrors.name && 'border-destructive')}
              />
              {formErrors.name && (
                <p className="text-xs text-destructive">{formErrors.name}</p>
              )}
            </div>
            <div className="space-y-2">
              <label className="text-sm font-medium text-foreground">
                {t('common.protocol')} <span className="text-destructive">*</span>
              </label>
              <Select
                value={formData.protocol}
                onValueChange={(v) => setFormData(prev => ({ ...prev, protocol: v }))}
              >
                <SelectTrigger className={cn(formErrors.protocol && 'border-destructive')}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="VMess">VMess</SelectItem>
                  <SelectItem value="Trojan">Trojan</SelectItem>
                  <SelectItem value="SS">Shadowsocks</SelectItem>
                  <SelectItem value="SOCKS5">SOCKS5</SelectItem>
                  <SelectItem value="HTTP">HTTP</SelectItem>
                </SelectContent>
              </Select>
              {formErrors.protocol && (
                <p className="text-xs text-destructive">{formErrors.protocol}</p>
              )}
            </div>
            <div className="grid grid-cols-3 gap-4">
              <div className="col-span-2 space-y-2">
                <label className="text-sm font-medium text-foreground">
                  {t('manualNodes.address')} <span className="text-destructive">*</span>
                </label>
                <Input
                  placeholder="192.168.1.1"
                  value={formData.address}
                  onChange={(e) => {
                    setFormData(prev => ({ ...prev, address: e.target.value }))
                    if (formErrors.address) setFormErrors(prev => ({ ...prev, address: undefined }))
                  }}
                  className={cn(formErrors.address && 'border-destructive')}
                />
                {formErrors.address && (
                  <p className="text-xs text-destructive">{formErrors.address}</p>
                )}
              </div>
              <div className="space-y-2">
                <label className="text-sm font-medium text-foreground">
                  {t('common.port')} <span className="text-destructive">*</span>
                </label>
                <Input
                  type="number"
                  placeholder="443"
                  value={formData.port}
                  onChange={(e) => {
                    setFormData(prev => ({ ...prev, port: e.target.value }))
                    if (formErrors.port) setFormErrors(prev => ({ ...prev, port: undefined }))
                  }}
                  className={cn(formErrors.port && 'border-destructive')}
                />
                {formErrors.port && (
                  <p className="text-xs text-destructive">{formErrors.port}</p>
                )}
              </div>
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setIsDialogOpen(false)} disabled={isSaving}>
              {t('common.cancel')}
            </Button>
            <Button onClick={handleSave} disabled={isSaving}>
              {isSaving ? (
                <>
                  <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                  {t('manualNodes.saving')}
                </>
              ) : (
                editingNode ? t('manualNodes.saveChanges') : t('manualNodes.addNode')
              )}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Delete confirmation */}
      <AlertDialog open={!!deleteConfirm} onOpenChange={(open) => !open && setDeleteConfirm(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{deleteConfirm && deleteConfirm.length > 1 ? t('manualNodes.deleteNodesTitle', { count: deleteConfirm.length }) : t('manualNodes.deleteNodeTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {t('manualNodes.deleteConfirm', { count: deleteConfirm?.length ?? 0 })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('common.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => deleteConfirm && handleDelete(deleteConfirm)}
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            >
              {t('common.delete')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
