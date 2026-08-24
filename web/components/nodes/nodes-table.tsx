'use client'

import { useState } from 'react'
import { cn } from '@/lib/utils'
import { ProxyNode } from '@/lib/types'
import { api, ApiError } from '@/lib/api'
import { StatusBadge } from '@/components/status-badge'
import { QualityBadge } from '@/components/quality-badge'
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
import { useI18n } from '@/lib/i18n'

interface NodesTableProps {
  nodes: ProxyNode[]
  selectedNodes: string[]
  onSelectNode: (id: string) => void
  onSelectAll: () => void
  onNodeClick: (node: ProxyNode) => void
  sortColumn?: string
  sortDirection?: 'asc' | 'desc'
  onSort?: (column: string) => void
  onChanged?: () => void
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
  onChanged,
}: NodesTableProps) {
  const { t } = useI18n()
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
    // Prefer the server-built canonical share-link (ss/vmess/trojan/vless/…
    // with credentials + transport intact) so the copied URI round-trips back
    // into a v2ray client. Fall back to a plain scheme://host:port for the
    // HTTP-family schemes when the backend did not build one. Matches the
    // sibling node-drawer.tsx copy handler so both components agree.
    let uri = node.uri
    if (!uri) {
      const host = node.host || node.name
      const port = node.port || 443
      uri = `${node.protocol.toLowerCase()}://${host}:${port}`
    }
    try {
      await navigator.clipboard.writeText(uri)
      toast.success(t('nodesTable.uriCopied'), {
        description: t('nodesTable.uriCopiedDesc', { name: node.name }),
      })
    } catch {
      toast.error(t('nodesTable.uriCopyFailed', { name: node.name }))
    }
  }

  const handleProbe = async (nodeId: string, nodeName: string) => {
    setLoadingNodeId(nodeId)
    try {
      const res = await api.nodes.probe(nodeId)
      if (res.healthy) {
        toast.success(t('nodesTable.probeCompleted'), {
          description: t('nodesTable.probeHealthy', { name: nodeName, latency: res.latency }),
        })
      } else {
        toast.error(t('nodesTable.probeFailed'), {
          description: res.error || t('nodesTable.probeNoResponse', { name: nodeName }),
        })
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('nodesTable.probeFailed')
      toast.error(t('nodesTable.probeFailed'), { description: msg })
    } finally {
      setLoadingNodeId(null)
      onChanged?.()
    }
  }

  const executeConfirmAction = async () => {
    if (!confirmAction) return

    setLoadingNodeId(confirmAction.nodeId)
    try {
      const { type, nodeId, nodeName } = confirmAction
      if (type === 'blacklist') {
        await api.nodes.blacklist(nodeId)
        toast.success(t('nodesTable.blacklistedTitle'), { description: t('nodesTable.blacklistedDesc', { name: nodeName }) })
      } else if (type === 'remove') {
        await api.nodes.remove(nodeId)
        toast.success(t('nodesTable.removedTitle'), { description: t('nodesTable.removedDesc', { name: nodeName }) })
      } else if (type === 'enable') {
        await api.nodes.enable(nodeId)
        toast.success(t('nodesTable.enabledTitle'), { description: t('nodesTable.enabledDesc', { name: nodeName }) })
      } else if (type === 'disable') {
        await api.nodes.disable(nodeId)
        toast.success(t('nodesTable.disabledTitle'), { description: t('nodesTable.disabledDesc', { name: nodeName }) })
      } else if (type === 'probe') {
        await api.nodes.probe(nodeId)
        toast.success(t('nodesTable.probeCompleted'), { description: t('nodesTable.probeFinished', { name: nodeName }) })
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('nodesTable.actionFailed')
      toast.error(t('nodesTable.actionFailed'), { description: msg })
    } finally {
      setLoadingNodeId(null)
      setConfirmAction(null)
      onChanged?.()
    }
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
                  aria-label={t('nodesTable.selectAll')}
                  className={cn(someSelected && 'opacity-50')}
                />
              </TableHead>
              <TableHead
                className="text-xs font-medium cursor-pointer hover:text-foreground transition-colors"
                onClick={() => handleSort('name')}
              >
                <div className="flex items-center gap-1">
                  {t('common.name')}
                  <SortIndicator column="name" />
                </div>
              </TableHead>
              <TableHead className="text-xs font-medium">{t('common.protocol')}</TableHead>
              <TableHead className="text-xs font-medium">{t('common.region')}</TableHead>
              <TableHead
                className="text-xs font-medium cursor-pointer hover:text-foreground transition-colors"
                onClick={() => handleSort('status')}
              >
                <div className="flex items-center gap-1">
                  {t('common.status')}
                  <SortIndicator column="status" />
                </div>
              </TableHead>
              <TableHead
                className="text-xs font-medium text-right cursor-pointer hover:text-foreground transition-colors"
                onClick={() => handleSort('latency')}
              >
                <div className="flex items-center justify-end gap-1">
                  {t('common.latency')}
                  <SortIndicator column="latency" />
                </div>
              </TableHead>
              <TableHead className="text-xs font-medium text-right">{t('nodesTable.conn')}</TableHead>
              <TableHead
                className="text-xs font-medium text-right cursor-pointer hover:text-foreground transition-colors"
                onClick={() => handleSort('successRate')}
              >
                <div className="flex items-center justify-end gap-1" title={t('nodeDrawer.probeRateHint')}>
                  {t('nodesTable.success')}
                  <SortIndicator column="successRate" />
                </div>
              </TableHead>
              <TableHead className="text-xs font-medium text-right">{t('nodesTable.failures')}</TableHead>
              <TableHead className="text-xs font-medium text-right" title={t('nodeDrawer.forwardRateHint')}>
                {t('nodesTable.forwardSuccess')}
              </TableHead>
              <TableHead className="text-xs font-medium text-right" title={t('quality.labelHint')}>
                {t('quality.label')}
              </TableHead>
              <TableHead className="text-xs font-medium">{t('common.source')}</TableHead>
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
                      aria-label={t('nodesTable.selectNode', { name: node.name })}
                    />
                  </TableCell>
                  <TableCell>
                    <div className="flex items-center gap-2">
                      <CountryBadge code={node.countryCode} name={node.country} />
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
                  <TableCell className="text-right" title={t('nodeDrawer.forwardRateHint')}>
                    <span className="text-sm tabular-nums text-muted-foreground">
                      {(node.forwardSuccessCount ?? 0).toLocaleString()}
                    </span>
                  </TableCell>
                  <TableCell className="text-right">
                    <QualityBadge score={node.ipQualityScore} type={node.ipQualityType} />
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
                          {t('nodesTable.probe')}
                        </DropdownMenuItem>
                        <DropdownMenuItem onClick={() => handleCopyUri(node)}>
                          <Copy className="mr-2 h-4 w-4" />
                          {t('nodesTable.copyUri')}
                        </DropdownMenuItem>
                        <DropdownMenuSeparator />
                        {node.status === 'blacklisted' ? (
                          <DropdownMenuItem onClick={() => setConfirmAction({ type: 'enable', nodeId: node.id, nodeName: node.name })}>
                            <Power className="mr-2 h-4 w-4" />
                            {t('common.enable')}
                          </DropdownMenuItem>
                        ) : (
                          <DropdownMenuItem onClick={() => setConfirmAction({ type: 'blacklist', nodeId: node.id, nodeName: node.name })}>
                            <Ban className="mr-2 h-4 w-4" />
                            {t('common.blackList')}
                          </DropdownMenuItem>
                        )}
                        <DropdownMenuItem
                          className="text-destructive"
                          onClick={() => setConfirmAction({ type: 'remove', nodeId: node.id, nodeName: node.name })}
                        >
                          <Trash2 className="mr-2 h-4 w-4" />
                          {t('common.delete')}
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
              {confirmAction?.type === 'blacklist' && t('nodesTable.blacklistNodeTitle')}
              {confirmAction?.type === 'remove' && t('nodesTable.removeNodeTitle')}
              {confirmAction?.type === 'enable' && t('nodesTable.enableNodeTitle')}
              {confirmAction?.type === 'disable' && t('nodesTable.disableNodeTitle')}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {confirmAction?.type === 'blacklist' && t('nodesTable.blacklistConfirm', { name: confirmAction.nodeName })}
              {confirmAction?.type === 'remove' && t('nodesTable.removeConfirm', { name: confirmAction?.nodeName })}
              {confirmAction?.type === 'enable' && t('nodesTable.enableConfirm', { name: confirmAction?.nodeName })}
              {confirmAction?.type === 'disable' && t('nodesTable.disableConfirm', { name: confirmAction?.nodeName })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('common.cancel')}</AlertDialogCancel>
            <AlertDialogAction onClick={executeConfirmAction}>
              {t('common.confirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}

// CountryBadge renders the country code as a logo-like pill: a colored
// background keyed off the code (so each country gets a stable, distinct hue),
// the flag emoji, and the ISO code text. Falls back to a muted "—/?" pill when
// the country is unknown so the column stays visually consistent.
function CountryBadge({ code, name }: { code?: string; name?: string }) {
  const { t } = useI18n()
  const cc = (code || '').toUpperCase()
  const flag = getFlagEmoji(cc)
  if (!cc) {
    return (
      <span
        title={name || t('common.unknown')}
        className="inline-flex h-5 min-w-[2rem] items-center justify-center gap-1 rounded-md bg-muted px-1.5 font-mono text-[10px] font-semibold tracking-wide text-muted-foreground"
      >
        ?
      </span>
    )
  }
  // Deterministic hue from the country code so each country always gets the
  // same color. Light, pastel-ish background + a readable foreground that
  // adapts to light/dark theme via color-mix.
  const hue = codeToHue(cc)
  return (
    <span
      title={name || cc}
      style={{
        backgroundColor: `hsl(${hue} 70% 45% / 0.14)`,
        color: `hsl(${hue} 70% 38%)`,
        borderColor: `hsl(${hue} 70% 45% / 0.25)`,
      }}
      className="inline-flex h-5 min-w-[2.25rem] items-center justify-center gap-1 rounded-md border px-1.5 font-mono text-[10px] font-semibold tracking-wide"
    >
      {flag && <span className="text-[11px] leading-none">{flag}</span>}
      <span>{cc}</span>
    </span>
  )
}

// codeToHue maps a 2-letter country code to a stable 0-359 hue. It hashes the
// characters so visually similar codes don't all collide on the same color.
function codeToHue(code: string): number {
  let h = 0
  for (let i = 0; i < code.length; i++) {
    h = (h * 31 + code.charCodeAt(i)) % 360
  }
  return h
}

// Helper function to get flag emoji from country code
function getFlagEmoji(countryCode: string): string {
  if (!countryCode || countryCode.length < 2) return ''
  const codePoints = countryCode
    .toUpperCase()
    .split('')
    .map((char) => 127397 + char.charCodeAt(0))
  return String.fromCodePoint(...codePoints)
}
