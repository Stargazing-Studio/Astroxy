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
      errors.name = 'Name is required'
    }
    
    if (!formData.address.trim()) {
      errors.address = 'Address is required'
    } else if (!/^[\w.-]+$/.test(formData.address)) {
      errors.address = 'Invalid address format'
    }
    
    const port = parseInt(formData.port)
    if (!formData.port) {
      errors.port = 'Port is required'
    } else if (isNaN(port) || port < 1 || port > 65535) {
      errors.port = 'Port must be 1-65535'
    }
    
    if (!formData.protocol) {
      errors.protocol = 'Protocol is required'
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
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Toggle failed'
      toast.error('Toggle failed', { description: msg })
    }
  }

  const handleDelete = async (ids: string[]) => {
    const count = ids.length
    try {
      await api.nodes.bulk(ids, 'remove')
      setSelectedNodes([])
      setDeleteConfirm(null)
      toast.success(`${count} node${count > 1 ? 's' : ''} deleted`, {
        description: 'Changes will take effect after pool reload',
      })
      nodesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Delete failed'
      toast.error('Delete failed', { description: msg })
      setDeleteConfirm(null)
    }
  }

  const handleReload = async () => {
    setIsReloading(true)
    try {
      await api.config.reload()
      setShowBanner(false)
      toast.success('Pool reloaded', {
        description: 'All changes are now active',
      })
      nodesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Reload failed'
      toast.error('Reload failed', { description: msg })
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
        toast.success('Node updated', {
          description: `${formData.name} has been updated`,
        })
      } else {
        await api.nodes.create({
          name: formData.name,
          protocol: formData.protocol as ProxyNode['protocol'],
          host: formData.address,
          port: parseInt(formData.port),
        })
        toast.success('Node added', {
          description: `${formData.name} has been added`,
        })
      }
      setShowBanner(true)
      setIsDialogOpen(false)
      nodesFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Save failed'
      toast.error('Save failed', { description: msg })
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
            <p className="text-sm font-medium text-status-pending">Reload Required</p>
            <p className="mt-1 text-xs text-muted-foreground">
              Manual node changes will take effect after the next pool reload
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
              Reload Pool
            </Button>
          </div>
        </div>
      )}

      {/* Header */}
      <div className="flex items-center justify-between">
        <div>
          <h3 className="text-sm font-medium text-foreground">Manual Nodes</h3>
          <p className="mt-1 text-xs text-muted-foreground">
            {nodes.length} nodes · {nodes.filter((n) => n.enabled).length} enabled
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
              Delete ({selectedNodes.length})
            </Button>
          )}
          <Button
            size="sm"
            className="gap-2"
            onClick={openAddDialog}
          >
            <Plus className="h-4 w-4" />
            Add Node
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
              <TableHead className="text-xs font-medium">Name</TableHead>
              <TableHead className="text-xs font-medium">Protocol</TableHead>
              <TableHead className="text-xs font-medium">Address</TableHead>
              <TableHead className="text-xs font-medium">Port</TableHead>
              <TableHead className="text-xs font-medium">Enabled</TableHead>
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
            <p className="text-sm text-muted-foreground">No manual nodes configured</p>
            <Button
              variant="outline"
              size="sm"
              className="mt-4"
              onClick={openAddDialog}
            >
              Add your first node
            </Button>
          </div>
        )}
      </div>

      {/* Add/Edit Dialog */}
      <Dialog open={isDialogOpen} onOpenChange={setIsDialogOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{editingNode ? 'Edit Node' : 'Add Manual Node'}</DialogTitle>
            <DialogDescription>
              {editingNode ? 'Update the node configuration below.' : 'Enter the details for your manual proxy node.'}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-4 py-4">
            <div className="space-y-2">
              <label className="text-sm font-medium text-foreground">
                Name <span className="text-destructive">*</span>
              </label>
              <Input 
                placeholder="My Custom Node" 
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
                Protocol <span className="text-destructive">*</span>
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
                  Address <span className="text-destructive">*</span>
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
                  Port <span className="text-destructive">*</span>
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
              Cancel
            </Button>
            <Button onClick={handleSave} disabled={isSaving}>
              {isSaving ? (
                <>
                  <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                  Saving...
                </>
              ) : (
                editingNode ? 'Save Changes' : 'Add Node'
              )}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Delete confirmation */}
      <AlertDialog open={!!deleteConfirm} onOpenChange={(open) => !open && setDeleteConfirm(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete Node{deleteConfirm && deleteConfirm.length > 1 ? 's' : ''}</AlertDialogTitle>
            <AlertDialogDescription>
              Are you sure you want to delete {deleteConfirm?.length} node{deleteConfirm && deleteConfirm.length > 1 ? 's' : ''}? This action cannot be undone.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction 
              onClick={() => deleteConfirm && handleDelete(deleteConfirm)}
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            >
              Delete
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
