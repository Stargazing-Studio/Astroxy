'use client'

import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Sheet, SheetContent, SheetHeader, SheetTitle } from '@/components/ui/sheet'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { StatusBadge } from '@/components/status-badge'
import { ProxyNode, formatBytes, formatRelativeTime } from '@/lib/mock-data'
import { api, ApiError } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { HealthEvent } from '@/lib/types'
import { cn } from '@/lib/utils'
import { toast } from 'sonner'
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
  Globe,
  Wifi,
  Clock,
  Activity,
  TrendingUp,
  TrendingDown,
  AlertCircle,
  Ban,
  RefreshCw,
  Trash2,
  Copy,
  Power,
  CheckCircle,
  XCircle,
  Loader2,
  ExternalLink,
} from 'lucide-react'

interface NodeDrawerProps {
  node: ProxyNode | null
  open: boolean
  onClose: () => void
}

type ActionType = 'probe' | 'blacklist' | 'remove' | 'enable'

export function NodeDrawer({ node, open, onClose }: NodeDrawerProps) {
  const [activeTab, setActiveTab] = useState('overview')
  const [confirmAction, setConfirmAction] = useState<ActionType | null>(null)
  const [loadingAction, setLoadingAction] = useState<ActionType | null>(null)

  // Fetch events relevant to this node whenever it changes.
  const eventsFetch = useFetch<HealthEvent[]>(
    () => (node ? api.events.list(100) : Promise.resolve([])),
    [node?.id],
  )

  if (!node) return null

  const successRate =
    node.successCount + node.failureCount > 0
      ? Math.round((node.successCount / (node.successCount + node.failureCount)) * 100)
      : 0

  // Filter timeline events for this node (match by name or id).
  const nodeEvents = (eventsFetch.data || [])
    .filter((e) => e.nodeName === node.name || e.nodeId === node.id)
    .slice(0, 10)

  const handleCopyUri = async () => {
    const host = node.host || node.name
    const port = node.port || 443
    const uri = `${node.protocol.toLowerCase()}://${host}:${port}`
    await navigator.clipboard.writeText(uri)
    toast.success('URI copied to clipboard')
  }

  const handleAction = async (action: ActionType) => {
    if (action === 'remove' || action === 'blacklist') {
      setConfirmAction(action)
      return
    }
    executeAction(action)
  }

  const executeAction = async (action: ActionType) => {
    setLoadingAction(action)
    setConfirmAction(null)

    try {
      if (action === 'probe') {
        const res = await api.nodes.probe(node.id)
        toast.success('Probe completed', {
          description: res.healthy
            ? `${node.name} responded in ${res.latency}ms`
            : res.error || `${node.name} did not respond`,
        })
      } else if (action === 'blacklist') {
        await api.nodes.blacklist(node.id)
        toast.success('Node blacklisted', { description: `${node.name} has been added to blacklist` })
      } else if (action === 'remove') {
        await api.nodes.remove(node.id)
        toast.success('Node removed', { description: `${node.name} has been removed` })
      } else if (action === 'enable') {
        await api.nodes.enable(node.id)
        toast.success('Node enabled', { description: `${node.name} is now active` })
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Action failed'
      toast.error('Action failed', { description: msg })
    } finally {
      setLoadingAction(null)
    }

    if (action === 'remove') {
      onClose()
    }
  }

  return (
    <>
      <Sheet open={open} onOpenChange={onClose}>
        <SheetContent className="w-[520px] overflow-y-auto border-l border-border bg-card p-0 sm:max-w-[520px]">
          <SheetHeader className="sticky top-0 z-10 border-b border-border bg-card/95 px-6 py-4 backdrop-blur-sm">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-3">
                <div className="flex h-10 w-10 items-center justify-center rounded-lg bg-muted">
                  <Globe className="h-5 w-5 text-muted-foreground" />
                </div>
                <div>
                  <SheetTitle className="text-lg font-semibold text-foreground">
                    {node.name}
                  </SheetTitle>
                  <p className="text-xs text-muted-foreground">
                    {node.protocol} · {node.country || node.countryCode || '-'}
                  </p>
                </div>
              </div>
              <div className="flex items-center gap-2">
                <StatusBadge status={node.status} />
                <Button variant="ghost" size="icon" className="h-8 w-8" onClick={handleCopyUri}>
                  <Copy className="h-4 w-4" />
                </Button>
              </div>
            </div>
          </SheetHeader>

          {/* Tabs */}
          <Tabs value={activeTab} onValueChange={setActiveTab} className="flex-1">
            <div className="sticky top-[73px] z-10 border-b border-border bg-card/95 px-6 backdrop-blur-sm">
              <TabsList className="h-10 w-full justify-start gap-4 rounded-none bg-transparent p-0">
                <TabsTrigger 
                  value="overview" 
                  className="h-10 rounded-none border-b-2 border-transparent px-0 pb-3 pt-3 data-[state=active]:border-primary data-[state=active]:bg-transparent"
                >
                  Overview
                </TabsTrigger>
                <TabsTrigger 
                  value="metrics" 
                  className="h-10 rounded-none border-b-2 border-transparent px-0 pb-3 pt-3 data-[state=active]:border-primary data-[state=active]:bg-transparent"
                >
                  Metrics
                </TabsTrigger>
                <TabsTrigger 
                  value="timeline" 
                  className="h-10 rounded-none border-b-2 border-transparent px-0 pb-3 pt-3 data-[state=active]:border-primary data-[state=active]:bg-transparent"
                >
                  Timeline
                </TabsTrigger>
                <TabsTrigger 
                  value="actions" 
                  className="h-10 rounded-none border-b-2 border-transparent px-0 pb-3 pt-3 data-[state=active]:border-primary data-[state=active]:bg-transparent"
                >
                  Actions
                </TabsTrigger>
              </TabsList>
            </div>

            {/* Overview Tab */}
            <TabsContent value="overview" className="mt-0 p-6">
              <div className="space-y-6">
                {/* Stats grid */}
                <div className="grid grid-cols-3 gap-4">
                  <div className="rounded-lg bg-muted/50 p-4">
                    <div className="flex items-center gap-2 text-muted-foreground">
                      <Clock className="h-4 w-4" />
                      <span className="text-xs">Latency</span>
                    </div>
                    <p className={cn(
                      "mt-2 text-xl font-semibold",
                      node.latency === 0 ? 'text-muted-foreground' :
                      node.latency < 100 ? 'text-status-healthy' :
                      node.latency < 200 ? 'text-status-pending' : 'text-status-unavailable'
                    )}>
                      {node.latency > 0 ? `${node.latency}ms` : '-'}
                    </p>
                  </div>
                  <div className="rounded-lg bg-muted/50 p-4">
                    <div className="flex items-center gap-2 text-muted-foreground">
                      <Wifi className="h-4 w-4" />
                      <span className="text-xs">Connections</span>
                    </div>
                    <p className="mt-2 text-xl font-semibold text-foreground">
                      {node.activeConnections}
                    </p>
                  </div>
                  <div className="rounded-lg bg-muted/50 p-4">
                    <div className="flex items-center gap-2 text-muted-foreground">
                      <Activity className="h-4 w-4" />
                      <span className="text-xs">Success Rate</span>
                    </div>
                    <p
                      className={cn(
                        'mt-2 text-xl font-semibold',
                        successRate >= 90
                          ? 'text-status-healthy'
                          : successRate >= 70
                            ? 'text-status-pending'
                            : 'text-status-unavailable'
                      )}
                    >
                      {successRate}%
                    </p>
                  </div>
                </div>

                {/* Latest error - prominent */}
                {node.latestError && (
                  <div className="rounded-xl border border-status-unavailable/30 bg-status-unavailable/5 p-4">
                    <div className="flex items-start gap-3">
                      <AlertCircle className="h-5 w-5 shrink-0 text-status-unavailable mt-0.5" />
                      <div>
                        <p className="text-sm font-medium text-status-unavailable">Latest Error</p>
                        <p className="mt-1 text-sm text-muted-foreground">{node.latestError}</p>
                        <p className="mt-2 text-xs text-muted-foreground">
                          {node.lastFailureAt ? formatRelativeTime(node.lastFailureAt) : 'Unknown'}
                        </p>
                      </div>
                    </div>
                  </div>
                )}

                {/* Node info */}
                <div className="space-y-3">
                  <h4 className="text-sm font-medium text-foreground">Details</h4>
                  <div className="space-y-2 text-sm">
                    <div className="flex items-center justify-between py-2 border-b border-border">
                      <span className="text-muted-foreground">Protocol</span>
                      <span className="font-mono text-foreground">{node.protocol}</span>
                    </div>
                    <div className="flex items-center justify-between py-2 border-b border-border">
                      <span className="text-muted-foreground">Region</span>
                      <span className="text-foreground">{node.region || '-'}</span>
                    </div>
                    <div className="flex items-center justify-between py-2 border-b border-border">
                      <span className="text-muted-foreground">Source</span>
                      <span className="text-foreground">{node.source || '-'}</span>
                    </div>
                    <div className="flex items-center justify-between py-2 border-b border-border">
                      <span className="text-muted-foreground">Created</span>
                      <span className="text-foreground">{formatRelativeTime(node.createdAt)}</span>
                    </div>
                    <div className="flex items-center justify-between py-2">
                      <span className="text-muted-foreground">ID</span>
                      <span className="font-mono text-xs text-muted-foreground">{node.id}</span>
                    </div>
                  </div>
                </div>
              </div>
            </TabsContent>

            {/* Metrics Tab */}
            <TabsContent value="metrics" className="mt-0 p-6">
              <div className="space-y-6">
                {/* Traffic stats */}
                <div className="space-y-3">
                  <h4 className="text-sm font-medium text-foreground">Traffic</h4>
                  <div className="grid grid-cols-2 gap-4">
                    <div className="flex items-center gap-3 rounded-lg border border-border p-4">
                      <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-primary/10">
                        <TrendingUp className="h-4 w-4 text-primary" />
                      </div>
                      <div>
                        <p className="text-xs text-muted-foreground">Upload</p>
                        <p className="text-lg font-semibold text-foreground">
                          {formatBytes(node.uploadTotal)}
                        </p>
                      </div>
                    </div>
                    <div className="flex items-center gap-3 rounded-lg border border-border p-4">
                      <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-status-healthy/10">
                        <TrendingDown className="h-4 w-4 text-status-healthy" />
                      </div>
                      <div>
                        <p className="text-xs text-muted-foreground">Download</p>
                        <p className="text-lg font-semibold text-foreground">
                          {formatBytes(node.downloadTotal)}
                        </p>
                      </div>
                    </div>
                  </div>
                </div>

                {/* Request stats */}
                <div className="space-y-3">
                  <h4 className="text-sm font-medium text-foreground">Requests</h4>
                  <div className="grid grid-cols-2 gap-4">
                    <div className="rounded-lg border border-border p-4">
                      <div className="flex items-center justify-between">
                        <span className="text-xs text-muted-foreground">Success</span>
                        <CheckCircle className="h-4 w-4 text-status-healthy" />
                      </div>
                      <p className="mt-2 text-2xl font-semibold text-status-healthy">
                        {node.successCount.toLocaleString()}
                      </p>
                    </div>
                    <div className="rounded-lg border border-border p-4">
                      <div className="flex items-center justify-between">
                        <span className="text-xs text-muted-foreground">Failures</span>
                        <XCircle className="h-4 w-4 text-status-unavailable" />
                      </div>
                      <p className="mt-2 text-2xl font-semibold text-status-unavailable">
                        {node.failureCount.toLocaleString()}
                      </p>
                    </div>
                  </div>
                </div>

                {/* Timestamps */}
                <div className="space-y-3">
                  <h4 className="text-sm font-medium text-foreground">Activity</h4>
                  <div className="space-y-2">
                    <div className="flex items-center justify-between rounded-lg bg-muted/30 px-4 py-3">
                      <span className="text-sm text-muted-foreground">Last Success</span>
                      <span className="text-sm font-medium text-status-healthy">
                        {node.lastSuccessAt ? formatRelativeTime(node.lastSuccessAt) : '-'}
                      </span>
                    </div>
                    <div className="flex items-center justify-between rounded-lg bg-muted/30 px-4 py-3">
                      <span className="text-sm text-muted-foreground">Last Failure</span>
                      <span className="text-sm font-medium text-status-unavailable">
                        {node.lastFailureAt ? formatRelativeTime(node.lastFailureAt) : '-'}
                      </span>
                    </div>
                  </div>
                </div>
              </div>
            </TabsContent>

            {/* Timeline Tab */}
            <TabsContent value="timeline" className="mt-0 p-6">
              <div className="space-y-4">
                {nodeEvents.length > 0 ? (
                  <div className="relative space-y-4">
                    {/* Timeline line */}
                    <div className="absolute left-[15px] top-2 bottom-2 w-0.5 bg-border" />
                    
                    {nodeEvents.map((event, index) => {
                      const Icon = event.type === 'healthy' || event.type === 'recovered' 
                        ? CheckCircle 
                        : event.type === 'blacklisted' 
                          ? Ban 
                          : XCircle
                      const iconColor = event.type === 'healthy' || event.type === 'recovered'
                        ? 'text-status-healthy bg-status-healthy/10'
                        : event.type === 'blacklisted'
                          ? 'text-status-blacklisted bg-status-blacklisted/10'
                          : 'text-status-unavailable bg-status-unavailable/10'
                      
                      return (
                        <div key={event.id} className="relative flex gap-4 pl-10">
                          <div className={cn('absolute left-0 flex h-8 w-8 items-center justify-center rounded-full', iconColor)}>
                            <Icon className="h-4 w-4" />
                          </div>
                          <div className="flex-1 rounded-lg bg-muted/30 p-3">
                            <div className="flex items-center justify-between">
                              <span className="text-sm font-medium text-foreground capitalize">
                                {event.type}
                              </span>
                              <span className="text-xs text-muted-foreground">
                                {formatRelativeTime(event.timestamp)}
                              </span>
                            </div>
                            <p className="mt-1 text-xs text-muted-foreground">
                              {event.message}
                            </p>
                          </div>
                        </div>
                      )
                    })}
                  </div>
                ) : (
                  <div className="flex flex-col items-center justify-center py-12 text-center">
                    <div className="flex h-12 w-12 items-center justify-center rounded-full bg-muted">
                      <Clock className="h-6 w-6 text-muted-foreground" />
                    </div>
                    <p className="mt-4 text-sm font-medium text-foreground">No events yet</p>
                    <p className="mt-1 text-xs text-muted-foreground">
                      Events will appear here when health checks run
                    </p>
                  </div>
                )}
              </div>
            </TabsContent>

            {/* Actions Tab */}
            <TabsContent value="actions" className="mt-0 p-6">
              <div className="space-y-4">
                <Button 
                  className="w-full justify-start gap-3 h-12" 
                  variant="secondary"
                  onClick={() => handleAction('probe')}
                  disabled={loadingAction !== null}
                >
                  {loadingAction === 'probe' ? (
                    <Loader2 className="h-5 w-5 animate-spin" />
                  ) : (
                    <RefreshCw className="h-5 w-5" />
                  )}
                  <div className="text-left">
                    <p className="font-medium">Probe Node</p>
                    <p className="text-xs text-muted-foreground">Check availability and latency</p>
                  </div>
                </Button>
                
                <Button 
                  className="w-full justify-start gap-3 h-12" 
                  variant="secondary"
                  onClick={handleCopyUri}
                >
                  <Copy className="h-5 w-5" />
                  <div className="text-left">
                    <p className="font-medium">Copy URI</p>
                    <p className="text-xs text-muted-foreground">Copy connection string to clipboard</p>
                  </div>
                </Button>
                
                {node.status === 'blacklisted' ? (
                  <Button 
                    className="w-full justify-start gap-3 h-12" 
                    variant="secondary"
                    onClick={() => handleAction('enable')}
                    disabled={loadingAction !== null}
                  >
                    {loadingAction === 'enable' ? (
                      <Loader2 className="h-5 w-5 animate-spin" />
                    ) : (
                      <Power className="h-5 w-5" />
                    )}
                    <div className="text-left">
                      <p className="font-medium">Enable Node</p>
                      <p className="text-xs text-muted-foreground">Remove from blacklist and activate</p>
                    </div>
                  </Button>
                ) : (
                  <Button 
                    className="w-full justify-start gap-3 h-12" 
                    variant="secondary"
                    onClick={() => handleAction('blacklist')}
                    disabled={loadingAction !== null}
                  >
                    {loadingAction === 'blacklist' ? (
                      <Loader2 className="h-5 w-5 animate-spin" />
                    ) : (
                      <Ban className="h-5 w-5" />
                    )}
                    <div className="text-left">
                      <p className="font-medium">Blacklist Node</p>
                      <p className="text-xs text-muted-foreground">Disable and add to blacklist</p>
                    </div>
                  </Button>
                )}
                
                <Button 
                  className="w-full justify-start gap-3 h-12 text-destructive hover:text-destructive" 
                  variant="secondary"
                  onClick={() => handleAction('remove')}
                  disabled={loadingAction !== null}
                >
                  {loadingAction === 'remove' ? (
                    <Loader2 className="h-5 w-5 animate-spin" />
                  ) : (
                    <Trash2 className="h-5 w-5" />
                  )}
                  <div className="text-left">
                    <p className="font-medium">Remove Node</p>
                    <p className="text-xs text-muted-foreground">Permanently delete this node</p>
                  </div>
                </Button>
              </div>
            </TabsContent>
          </Tabs>
        </SheetContent>
      </Sheet>

      {/* Confirm Dialog */}
      <AlertDialog open={!!confirmAction} onOpenChange={(open) => !open && setConfirmAction(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {confirmAction === 'blacklist' ? 'Blacklist Node' : 'Remove Node'}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {confirmAction === 'blacklist' 
                ? `Are you sure you want to blacklist "${node.name}"? This node will no longer be used for connections.`
                : `Are you sure you want to remove "${node.name}"? This action cannot be undone.`
              }
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={() => executeAction(confirmAction!)}>
              Confirm
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
