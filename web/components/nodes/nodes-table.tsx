'use client'

import { useState } from 'react'
import { cn } from '@/lib/utils'
import { ProxyNode } from '@/lib/mock-data'
import { StatusBadge } from '@/components/status-badge'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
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
import { Button } from '@/components/ui/button'
import { toast } from 'sonner'
import { 
  MoreHorizontal, 
  RefreshCw, 
  Ban, 
  Trash2, 
  Copy, 
  ArrowUp, 
  ArrowDown,
  Power,
  PowerOff,
  Loader2,
  CheckCircle2,
} from 'lucide-react'

interface NodesTableProps {
  nodes: ProxyNode[]
  selectedNodes: string[]
  onSelectNode: (id: string) => void
  onSelectAll: () => void
  onNodeClick: (node: ProxyNode) => void
  sortColumn?: string
  sortDirection?: 'asc' | 'desc'
  onSort?: (column: string) => void
}

type ConfirmAction = {
  type: 'probe' | 'blacklist' | 'remove' | 'enable' | 'disable'
  nodeId: string
  nodeName: string
}

export function NodesTable({
  nodes,
  selectedNodes,
  onSelectNode,
  onSelectAll,
  onNodeClick,
  sortColumn,
  sortDirection,
  onSort,
}: NodesTableProps) {
  const allSelected = nodes.length > 0 && selectedNodes.length === nodes.length
  const someSelected = selectedNodes.length > 0 && selectedNodes.length < nodes.length
  const [confirmAction, setConfirmAction] = useState<ConfirmAction | null>(null)
  const [loadingNodeId, setLoadingNodeId] = useState<string | null>(null)

  const SortIndicator = ({ column }: { column: string }) => {
    if (sortColumn !== column) return null
    return sortDirection === 'asc' ? (
      <ArrowUp className="h-3 w-3" />
    ) : (
      <ArrowDown className="h-3 w-3" />
    )
  }

  const handleSort = (column: string) => {
    onSort?.(column)
  }

  const handleCopyUri = async (node: ProxyNode) => {
    const uri = `${node.protocol.toLowerCase()}://${node.name}@example.com:443`
    await navigator.clipboard.writeText(uri)
    toast.success('URI copied to clipboard', {
      description: `${node.name} connection string copied`,
    })
  }

  const handleProbe = async (nodeId: string, nodeName: string) => {
    setLoadingNodeId(nodeId)
    await new Promise(resolve => setTimeout(resolve, 2000))
    setLoadingNodeId(null)
    
    const success = Math.random() > 0.3
    if (success) {
      toast.success('Probe completed', {
        description: `${nodeName} is responding normally (${Math.round(Math.random() * 100 + 50)}ms)`,
      })
    } else {
      toast.error('Probe failed', {
        description: `${nodeName} is not responding`,
      })
    }
  }

  const executeConfirmAction = async () => {
    if (!confirmAction) return
    
    setLoadingNodeId(confirmAction.nodeId)
    await new Promise(resolve => setTimeout(resolve, 1500))
    setLoadingNodeId(null)
    
    const actionMessages = {
      blacklist: { success: 'Node blacklisted', desc: `${confirmAction.nodeName} has been added to blacklist` },
      remove: { success: 'Node removed', desc: `${confirmAction.nodeName} has been removed` },
      enable: { success: 'Node enabled', desc: `${confirmAction.nodeName} is now active` },
      disable: { success: 'Node disabled', desc: `${confirmAction.nodeName} is now disabled` },
      probe: { success: 'Probe completed', desc: `${confirmAction.nodeName} check finished` },
    }
    
    const msg = actionMessages[confirmAction.type]
    toast.success(msg.success, { description: msg.desc })
    setConfirmAction(null)
  }

  return (
    <>
      <div className="rounded-2xl border border-border bg-card overflow-hidden">
        <Table>
          <TableHeader>
            <TableRow className="bg-muted/30 hover:bg-muted/30">
              <TableHead className="w-[40px]">
                <Checkbox
                  checked={allSelected}
                  onCheckedChange={onSelectAll}
                  aria-label="Select all"
                  className={cn(someSelected && 'opacity-50')}
                />
              </TableHead>
              <TableHead 
                className="text-xs font-medium cursor-pointer hover:text-foreground transition-colors"
                onClick={() => handleSort('name')}
              >
                <div className="flex items-center gap-1">
                  Name
                  <SortIndicator column="name" />
                </div>
              </TableHead>
              <TableHead className="text-xs font-medium">Protocol</TableHead>
              <TableHead className="text-xs font-medium">Region</TableHead>
              <TableHead 
                className="text-xs font-medium cursor-pointer hover:text-foreground transition-colors"
                onClick={() => handleSort('status')}
              >
                <div className="flex items-center gap-1">
                  Status
                  <SortIndicator column="status" />
                </div>
              </TableHead>
              <TableHead 
                className="text-xs font-medium text-right cursor-pointer hover:text-foreground transition-colors"
                onClick={() => handleSort('latency')}
              >
                <div className="flex items-center justify-end gap-1">
                  Latency
                  <SortIndicator column="latency" />
                </div>
              </TableHead>
              <TableHead className="text-xs font-medium text-right">Conn.</TableHead>
              <TableHead 
                className="text-xs font-medium text-right cursor-pointer hover:text-foreground transition-colors"
                onClick={() => handleSort('successRate')}
              >
                <div className="flex items-center justify-end gap-1">
                  Success
                  <SortIndicator column="successRate" />
                </div>
              </TableHead>
              <TableHead className="text-xs font-medium text-right">Failures</TableHead>
              <TableHead className="text-xs font-medium">Source</TableHead>
              <TableHead className="w-[40px]" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {nodes.map((node) => {
              const isSelected = selectedNodes.includes(node.id)
              const isLoading = loadingNodeId === node.id
              return (
                <TableRow
                  key={node.id}
                  className={cn(
                    'cursor-pointer transition-colors',
                    isSelected && 'bg-primary/5',
                    isLoading && 'opacity-50'
                  )}
                  onClick={() => onNodeClick(node)}
                >
                  <TableCell onClick={(e) => e.stopPropagation()}>
                    <Checkbox
                      checked={isSelected}
                      onCheckedChange={() => onSelectNode(node.id)}
                      aria-label={`Select ${node.name}`}
                    />
                  </TableCell>
                  <TableCell>
                    <div className="flex items-center gap-2">
                      <span className="text-lg">{getFlagEmoji(node.countryCode)}</span>
                      <span className="text-sm font-medium text-foreground">
                        {node.name}
                      </span>
                      {isLoading && <Loader2 className="h-3 w-3 animate-spin text-muted-foreground" />}
                    </div>
                  </TableCell>
                  <TableCell>
                    <span className="rounded bg-muted px-2 py-1 font-mono text-xs text-muted-foreground">
                      {node.protocol}
                    </span>
                  </TableCell>
                  <TableCell>
                    <span className="text-sm text-muted-foreground">{node.region}</span>
                  </TableCell>
                  <TableCell>
                    <StatusBadge status={node.status} size="sm" />
                  </TableCell>
                  <TableCell className="text-right">
                    <span
                      className={cn(
                        'text-sm tabular-nums',
                        node.latency === 0
                          ? 'text-muted-foreground'
                          : node.latency < 100
                            ? 'text-status-healthy'
                            : node.latency < 200
                              ? 'text-status-pending'
                              : 'text-status-unavailable'
                      )}
                    >
                      {node.latency > 0 ? `${node.latency}ms` : '-'}
                    </span>
                  </TableCell>
                  <TableCell className="text-right">
                    <span className="text-sm tabular-nums text-muted-foreground">
                      {node.activeConnections}
                    </span>
                  </TableCell>
                  <TableCell className="text-right">
                    <span className="text-sm tabular-nums text-status-healthy">
                      {node.successCount.toLocaleString()}
                    </span>
                  </TableCell>
                  <TableCell className="text-right">
                    <span className="text-sm tabular-nums text-status-unavailable">
                      {node.failureCount.toLocaleString()}
                    </span>
                  </TableCell>
                  <TableCell>
                    <span className="text-sm text-muted-foreground">{node.source}</span>
                  </TableCell>
                  <TableCell onClick={(e) => e.stopPropagation()}>
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild>
                        <Button variant="ghost" size="icon" className="h-8 w-8">
                          <MoreHorizontal className="h-4 w-4" />
                        </Button>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end">
                        <DropdownMenuItem onClick={() => handleProbe(node.id, node.name)}>
                          <RefreshCw className="mr-2 h-4 w-4" />
                          Probe
                        </DropdownMenuItem>
                        <DropdownMenuItem onClick={() => handleCopyUri(node)}>
                          <Copy className="mr-2 h-4 w-4" />
                          Copy URI
                        </DropdownMenuItem>
                        <DropdownMenuSeparator />
                        {node.status === 'blacklisted' ? (
                          <DropdownMenuItem onClick={() => setConfirmAction({ type: 'enable', nodeId: node.id, nodeName: node.name })}>
                            <Power className="mr-2 h-4 w-4" />
                            Enable
                          </DropdownMenuItem>
                        ) : (
                          <DropdownMenuItem onClick={() => setConfirmAction({ type: 'blacklist', nodeId: node.id, nodeName: node.name })}>
                            <Ban className="mr-2 h-4 w-4" />
                            Blacklist
                          </DropdownMenuItem>
                        )}
                        <DropdownMenuItem 
                          className="text-destructive"
                          onClick={() => setConfirmAction({ type: 'remove', nodeId: node.id, nodeName: node.name })}
                        >
                          <Trash2 className="mr-2 h-4 w-4" />
                          Remove
                        </DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      </div>

      {/* Confirm Dialog */}
      <AlertDialog open={!!confirmAction} onOpenChange={(open) => !open && setConfirmAction(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {confirmAction?.type === 'blacklist' && 'Blacklist Node'}
              {confirmAction?.type === 'remove' && 'Remove Node'}
              {confirmAction?.type === 'enable' && 'Enable Node'}
              {confirmAction?.type === 'disable' && 'Disable Node'}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {confirmAction?.type === 'blacklist' && `Are you sure you want to blacklist "${confirmAction.nodeName}"? This node will no longer be used for connections.`}
              {confirmAction?.type === 'remove' && `Are you sure you want to remove "${confirmAction?.nodeName}"? This action cannot be undone.`}
              {confirmAction?.type === 'enable' && `Are you sure you want to enable "${confirmAction?.nodeName}"? This node will be available for connections.`}
              {confirmAction?.type === 'disable' && `Are you sure you want to disable "${confirmAction?.nodeName}"? This node will not be used for connections.`}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={executeConfirmAction}>
              Confirm
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}

// Helper function to get flag emoji from country code
function getFlagEmoji(countryCode: string): string {
  const codePoints = countryCode
    .toUpperCase()
    .split('')
    .map((char) => 127397 + char.charCodeAt(0))
  return String.fromCodePoint(...codePoints)
}
