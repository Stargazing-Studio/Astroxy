'use client'

import { useEffect, useState } from 'react'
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
import { Paginated, ProxyNode } from '@/lib/types'
import { Plus, Trash2, Pencil, Loader2 } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

interface ManualNode {
  id: string
  name: string
  protocol: string
  address: string
  port: number
  enabled: boolean
  uri?: string
}

interface FormErrors {
  name?: string
  address?: string
  port?: string
  protocol?: string
}

export function ManualNodesPanel({ readOnly = false }: { readOnly?: boolean }) {
  const { t } = useI18n()
  const [selectedNodes, setSelectedNodes] = useState<string[]>([])
  const [isDialogOpen, setIsDialogOpen] = useState(false)
  const [editingNode, setEditingNode] = useState<ManualNode | null>(null)
  const [page, setPage] = useState(1)
  const [isDeleting, setIsDeleting] = useState(false)
  const [togglingId, setTogglingId] = useState<string | null>(null)
  const [deleteConfirm, setDeleteConfirm] = useState<string[] | null>(null)

  const nodesFetch = useFetch<Paginated<ProxyNode>>(
    (signal) => api.nodes.list({ source: 'manual', page, size: 100 }, signal),
    [page],
  )
  const total = nodesFetch.data?.total || 0
  const totalPages = Math.max(1, Math.ceil(total / 100))
  useEffect(() => { setSelectedNodes([]) }, [page])
  useEffect(() => {
    if (nodesFetch.data && !nodesFetch.loading && page > totalPages) setPage(totalPages)
  }, [nodesFetch.data, nodesFetch.loading, page, totalPages])

  // Map ProxyNode -> the ManualNode row shape used by the form/table.
  const toManual = (n: ProxyNode): ManualNode => ({
    id: n.id,
    name: n.name,
    protocol: n.protocol,
    address: n.host || '',
    port: n.port || 0,
    enabled: n.enabled ?? n.status !== 'disabled',
    uri: n.uri,
  })

  const nodes = (nodesFetch.data?.items || []).map(toManual)
  
  // Form state
  const [formData, setFormData] = useState({
    name: '',
    protocol: 'HTTP',
    address: '',
    port: '',
    username: '',
    password: '',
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
    } else if (/[\s/?#@]/.test(formData.address.trim()) || !/^[\w.:[\]%-]+$/.test(formData.address.trim())) {
      errors.address = t('manualNodes.addressInvalid')
    }

    const port = Number(formData.port)
    if (!formData.port) {
      errors.port = t('manualNodes.portRequired')
    } else if (!Number.isInteger(port) || port < 1 || port > 65535) {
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
    if (readOnly) return
    const node = nodes.find((n) => n.id === id)
    if (!node || togglingId) return
    setTogglingId(id)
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
    } finally {
      setTogglingId(null)
    }
  }

  const handleDelete = async (ids: string[]) => {
    if (readOnly || isDeleting) return
    setIsDeleting(true)
    try {
      const result = await api.nodes.bulk(ids, 'remove')
      const count = result.affected
      if (result.errors?.length) {
        toast.error(t('manualNodes.deleteFailed'), { description: result.errors.map((e) => e.error).join('; ') })
        nodesFetch.refresh()
        return
      }
      setSelectedNodes([])
      setDeleteConfirm(null)
      toast.success(count === 1 ? t('manualNodes.deletedOne', { count }) : t('manualNodes.deletedMany', { count }), {
        description: t('manualNodes.deletedDesc'),
      })
      nodesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('manualNodes.deleteFailed')
      toast.error(t('manualNodes.deleteFailed'), { description: msg })
    } finally {
      setIsDeleting(false)
    }
  }

  const openAddDialog = () => {
    setEditingNode(null)
    setFormData({ name: '', protocol: 'HTTP', address: '', port: '', username: '', password: '' })
    setFormErrors({})
    setIsDialogOpen(true)
  }

  const openEditDialog = (node: ManualNode) => {
    setEditingNode(node)
    let username = '', password = ''
    if (node.uri && ['HTTP', 'HTTPS', 'SOCKS4', 'SOCKS5'].includes(node.protocol)) {
      try {
        const uri = new URL(node.uri)
        username = decodeURIComponent(uri.username)
        password = decodeURIComponent(uri.password)
      } catch {}
    }
    setFormData({
      name: node.name,
      protocol: node.protocol,
      address: node.address,
      port: node.port.toString(),
      username,
      password,
    })
    setFormErrors({})
    setIsDialogOpen(true)
  }

  const handleSave = async () => {
    if (readOnly || !validateForm()) return

    setIsSaving(true)
    try {
      if (editingNode) {
        await api.nodes.update(editingNode.id, {
          name: formData.name,
          protocol: formData.protocol as ProxyNode['protocol'],
          host: formData.address.trim(),
          port: Number(formData.port),
          ...(['HTTP', 'HTTPS', 'SOCKS4', 'SOCKS5'].includes(formData.protocol) ? { username: formData.username, password: formData.password } : {}),
        })
        toast.success(t('manualNodes.updatedTitle'), {
          description: t('manualNodes.updatedDesc', { name: formData.name }),
        })
      } else {
        await api.nodes.create({
          name: formData.name,
          protocol: formData.protocol as ProxyNode['protocol'],
          host: formData.address.trim(),
          port: Number(formData.port),
          ...(['HTTP', 'HTTPS', 'SOCKS4', 'SOCKS5'].includes(formData.protocol) ? { username: formData.username, password: formData.password } : {}),
        })
        toast.success(t('manualNodes.addedTitle'), {
          description: t('manualNodes.addedDesc', { name: formData.name }),
        })
      }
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
      {/* Header */}
      <div className="flex items-center justify-between">
        <div>
          <h3 className="text-sm font-medium text-foreground">{t('manualNodes.title')}</h3>
          <p className="mt-1 text-xs text-muted-foreground">
            {t('manualNodes.countSummary', { total, enabled: nodes.filter((n) => n.enabled).length })}
          </p>
        </div>
        <div className="flex items-center gap-2">
          {!readOnly && selectedNodes.length > 0 && (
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
            disabled={readOnly}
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
                    disabled={readOnly || togglingId === node.id}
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
                      disabled={readOnly}
                      aria-label={t('common.edit')}
                    >
                      <Pencil className="h-4 w-4" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      className="h-8 w-8 text-destructive"
                      onClick={() => setDeleteConfirm([node.id])}
                      disabled={readOnly}
                      aria-label={t('common.delete')}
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

        {nodesFetch.error && <div role="alert" className="p-4 text-sm text-destructive">{nodesFetch.error}<Button variant="outline" className="ml-3" onClick={() => nodesFetch.refresh()}>{t('common.retry')}</Button></div>}
        {!nodesFetch.loading && !nodesFetch.error && nodes.length === 0 && (
          <div className="flex flex-col items-center justify-center py-12">
            <p className="text-sm text-muted-foreground">{t('manualNodes.empty')}</p>
            <Button
              variant="outline"
              size="sm"
              className="mt-4"
              onClick={openAddDialog}
              disabled={readOnly}
            >
              {t('manualNodes.addFirst')}
            </Button>
          </div>
        )}
      </div>

      {total > 100 && <div className="flex items-center justify-end gap-3 text-sm">
        <Button variant="outline" disabled={page === 1 || nodesFetch.loading} onClick={() => setPage(page - 1)}>{t('common.previous')}</Button>
        <span>{t('nodes.pageOf', { current: page, total: totalPages })}</span>
        <Button variant="outline" disabled={page >= totalPages || nodesFetch.loading} onClick={() => setPage(page + 1)}>{t('common.next')}</Button>
      </div>}

      {/* Add/Edit Dialog */}
      <Dialog open={isDialogOpen} onOpenChange={setIsDialogOpen}>
        <DialogContent className="max-h-[90dvh] overflow-y-auto">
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
                disabled={!!editingNode}
                onValueChange={(v) => setFormData(prev => ({ ...prev, protocol: v }))}
              >
                <SelectTrigger className={cn(formErrors.protocol && 'border-destructive')}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {editingNode && !['HTTP', 'HTTPS', 'SOCKS4', 'SOCKS5'].includes(editingNode.protocol) && <SelectItem value={editingNode.protocol}>{editingNode.protocol}</SelectItem>}
                  <SelectItem value="HTTPS">HTTPS</SelectItem>
                  <SelectItem value="SOCKS4">SOCKS4</SelectItem>
                  <SelectItem value="SOCKS5">SOCKS5</SelectItem>
                  <SelectItem value="HTTP">HTTP</SelectItem>
                </SelectContent>
              </Select>
              <p className="text-xs text-muted-foreground">{t('manualNodes.importProtocols')}</p>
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
            {['HTTP', 'HTTPS', 'SOCKS4', 'SOCKS5'].includes(formData.protocol) && <div className="grid grid-cols-2 gap-4">
              <label className="space-y-2 text-sm">{t('manualNodes.username')}<Input autoComplete="off" value={formData.username} onChange={(e) => setFormData(prev => ({ ...prev, username: e.target.value }))} /></label>
              <label className="space-y-2 text-sm">{t('manualNodes.password')}<Input type="password" autoComplete="new-password" value={formData.password} onChange={(e) => setFormData(prev => ({ ...prev, password: e.target.value }))} /></label>
            </div>}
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
              disabled={isDeleting} onClick={(event) => { event.preventDefault(); if (deleteConfirm) void handleDelete(deleteConfirm) }}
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
