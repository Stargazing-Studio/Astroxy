'use client'

import { useState, useMemo } from 'react'
import { AppShell } from '@/components/app-shell'
import { NodesTable } from '@/components/nodes/nodes-table'
import { NodeDrawer } from '@/components/nodes/node-drawer'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  DropdownMenuCheckboxItem,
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
import { mockNodes, ProxyNode, NodeStatus } from '@/lib/mock-data'
import { cn } from '@/lib/utils'
import { toast } from 'sonner'
import {
  Search,
  Filter,
  RefreshCw,
  Ban,
  Trash2,
  ChevronDown,
  SlidersHorizontal,
  X,
  ChevronLeft,
  ChevronRight,
  Loader2,
  Power,
  Columns,
  Bookmark,
  Check,
} from 'lucide-react'

const protocols = ['All', 'HTTP', 'HTTPS', 'SOCKS5', 'SS', 'VMess', 'Trojan']
const regions = ['All', 'Asia Pacific', 'Europe', 'North America', 'Oceania']
const statuses: ('all' | NodeStatus)[] = ['all', 'healthy', 'pending', 'unavailable', 'blacklisted']

const PAGE_SIZE_OPTIONS = [10, 25, 50, 100]

// Saved filter presets
const savedFilters = [
  { id: '1', name: 'Healthy Asia', protocol: 'All', region: 'Asia Pacific', status: 'healthy' as NodeStatus },
  { id: '2', name: 'All Blacklisted', protocol: 'All', region: 'All', status: 'blacklisted' as NodeStatus },
  { id: '3', name: 'VMess EU', protocol: 'VMess', region: 'Europe', status: 'all' as const },
]

export default function NodesPage() {
  const [searchQuery, setSearchQuery] = useState('')
  const [selectedProtocol, setSelectedProtocol] = useState('All')
  const [selectedRegion, setSelectedRegion] = useState('All')
  const [selectedStatus, setSelectedStatus] = useState<'all' | NodeStatus>('all')
  const [showOnlyHealthy, setShowOnlyHealthy] = useState(false)
  const [selectedNodes, setSelectedNodes] = useState<string[]>([])
  const [selectedNode, setSelectedNode] = useState<ProxyNode | null>(null)
  const [drawerOpen, setDrawerOpen] = useState(false)
  
  // Pagination
  const [currentPage, setCurrentPage] = useState(1)
  const [pageSize, setPageSize] = useState(25)
  
  // Sorting
  const [sortColumn, setSortColumn] = useState<string | undefined>(undefined)
  const [sortDirection, setSortDirection] = useState<'asc' | 'desc'>('asc')
  
  // Column visibility
  const [visibleColumns, setVisibleColumns] = useState({
    name: true,
    protocol: true,
    region: true,
    status: true,
    latency: true,
    connections: true,
    success: true,
    failures: true,
    source: true,
  })
  
  // Bulk action state
  const [bulkAction, setBulkAction] = useState<'probe' | 'blacklist' | 'remove' | 'enable' | null>(null)
  const [bulkLoading, setBulkLoading] = useState(false)

  const filteredNodes = useMemo(() => {
    let result = mockNodes.filter((node) => {
      // Search filter
      if (
        searchQuery &&
        !node.name.toLowerCase().includes(searchQuery.toLowerCase()) &&
        !node.country.toLowerCase().includes(searchQuery.toLowerCase())
      ) {
        return false
      }

      // Protocol filter
      if (selectedProtocol !== 'All' && node.protocol !== selectedProtocol) {
        return false
      }

      // Region filter
      if (selectedRegion !== 'All' && node.region !== selectedRegion) {
        return false
      }

      // Status filter
      if (selectedStatus !== 'all' && node.status !== selectedStatus) {
        return false
      }

      // Show only healthy
      if (showOnlyHealthy && node.status !== 'healthy') {
        return false
      }

      return true
    })
    
    // Sorting
    if (sortColumn) {
      result = [...result].sort((a, b) => {
        let aVal: any, bVal: any
        
        switch (sortColumn) {
          case 'name':
            aVal = a.name.toLowerCase()
            bVal = b.name.toLowerCase()
            break
          case 'status':
            aVal = a.status
            bVal = b.status
            break
          case 'latency':
            aVal = a.latency
            bVal = b.latency
            break
          case 'successRate':
            aVal = a.successCount / (a.successCount + a.failureCount)
            bVal = b.successCount / (b.successCount + b.failureCount)
            break
          default:
            return 0
        }
        
        if (aVal < bVal) return sortDirection === 'asc' ? -1 : 1
        if (aVal > bVal) return sortDirection === 'asc' ? 1 : -1
        return 0
      })
    }
    
    return result
  }, [searchQuery, selectedProtocol, selectedRegion, selectedStatus, showOnlyHealthy, sortColumn, sortDirection])

  // Pagination
  const totalPages = Math.ceil(filteredNodes.length / pageSize)
  const paginatedNodes = useMemo(() => {
    const start = (currentPage - 1) * pageSize
    return filteredNodes.slice(start, start + pageSize)
  }, [filteredNodes, currentPage, pageSize])

  const handleSelectNode = (id: string) => {
    setSelectedNodes((prev) =>
      prev.includes(id) ? prev.filter((n) => n !== id) : [...prev, id]
    )
  }

  const handleSelectAll = () => {
    if (selectedNodes.length === paginatedNodes.length) {
      setSelectedNodes([])
    } else {
      setSelectedNodes(paginatedNodes.map((n) => n.id))
    }
  }

  const handleNodeClick = (node: ProxyNode) => {
    setSelectedNode(node)
    setDrawerOpen(true)
  }
  
  const handleSort = (column: string) => {
    if (sortColumn === column) {
      setSortDirection(sortDirection === 'asc' ? 'desc' : 'asc')
    } else {
      setSortColumn(column)
      setSortDirection('asc')
    }
  }

  const clearFilters = () => {
    setSearchQuery('')
    setSelectedProtocol('All')
    setSelectedRegion('All')
    setSelectedStatus('all')
    setShowOnlyHealthy(false)
    setCurrentPage(1)
  }
  
  const applyPreset = (preset: typeof savedFilters[0]) => {
    setSelectedProtocol(preset.protocol)
    setSelectedRegion(preset.region)
    setSelectedStatus(preset.status)
    setCurrentPage(1)
  }
  
  const executeBulkAction = async () => {
    if (!bulkAction) return
    
    setBulkLoading(true)
    
    // Simulate action
    await new Promise(resolve => setTimeout(resolve, 2000))
    
    const actionMessages = {
      probe: { title: 'Batch probe completed', desc: `${selectedNodes.length} nodes checked` },
      blacklist: { title: 'Nodes blacklisted', desc: `${selectedNodes.length} nodes added to blacklist` },
      remove: { title: 'Nodes removed', desc: `${selectedNodes.length} nodes have been removed` },
      enable: { title: 'Nodes enabled', desc: `${selectedNodes.length} nodes are now active` },
    }
    
    toast.success(actionMessages[bulkAction].title, {
      description: actionMessages[bulkAction].desc,
    })
    
    setBulkLoading(false)
    setBulkAction(null)
    setSelectedNodes([])
  }

  const hasActiveFilters =
    searchQuery ||
    selectedProtocol !== 'All' ||
    selectedRegion !== 'All' ||
    selectedStatus !== 'all' ||
    showOnlyHealthy

  return (
    <AppShell
      title="Nodes"
      subtitle={`${filteredNodes.length} nodes${selectedNodes.length > 0 ? ` · ${selectedNodes.length} selected` : ''}`}
    >
      <div className="space-y-4 animate-fade-in">
        {/* Toolbar */}
        <div className="flex items-center justify-between gap-4">
          <div className="flex items-center gap-3">
            {/* Search */}
            <div className="relative">
              <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                type="search"
                placeholder="Search nodes..."
                value={searchQuery}
                onChange={(e) => {
                  setSearchQuery(e.target.value)
                  setCurrentPage(1)
                }}
                className="h-9 w-[240px] pl-9"
              />
            </div>

            {/* Protocol filter */}
            <Select value={selectedProtocol} onValueChange={(v) => { setSelectedProtocol(v); setCurrentPage(1) }}>
              <SelectTrigger className="h-9 w-[120px]">
                <SelectValue placeholder="Protocol" />
              </SelectTrigger>
              <SelectContent>
                {protocols.map((protocol) => (
                  <SelectItem key={protocol} value={protocol}>
                    {protocol}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            {/* Region filter */}
            <Select value={selectedRegion} onValueChange={(v) => { setSelectedRegion(v); setCurrentPage(1) }}>
              <SelectTrigger className="h-9 w-[140px]">
                <SelectValue placeholder="Region" />
              </SelectTrigger>
              <SelectContent>
                {regions.map((region) => (
                  <SelectItem key={region} value={region}>
                    {region}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            {/* Status filter */}
            <Select
              value={selectedStatus}
              onValueChange={(value) => { setSelectedStatus(value as 'all' | NodeStatus); setCurrentPage(1) }}
            >
              <SelectTrigger className="h-9 w-[130px]">
                <SelectValue placeholder="Status" />
              </SelectTrigger>
              <SelectContent>
                {statuses.map((status) => (
                  <SelectItem key={status} value={status}>
                    {status === 'all' ? 'All Status' : status.charAt(0).toUpperCase() + status.slice(1)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            {/* Clear filters */}
            {hasActiveFilters && (
              <Button
                variant="ghost"
                size="sm"
                className="h-9 gap-1 text-muted-foreground"
                onClick={clearFilters}
              >
                <X className="h-3 w-3" />
                Clear
              </Button>
            )}
          </div>

          <div className="flex items-center gap-2">
            {/* Saved Filters */}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="outline" size="sm" className="h-9 gap-2">
                  <Bookmark className="h-4 w-4" />
                  Presets
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                {savedFilters.map((preset) => (
                  <DropdownMenuItem key={preset.id} onClick={() => applyPreset(preset)}>
                    {preset.name}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
            
            {/* Column visibility */}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="outline" size="sm" className="h-9 gap-2">
                  <Columns className="h-4 w-4" />
                  Columns
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                {Object.entries(visibleColumns).map(([key, value]) => (
                  <DropdownMenuCheckboxItem
                    key={key}
                    checked={value}
                    onCheckedChange={(checked) => setVisibleColumns(prev => ({ ...prev, [key]: checked }))}
                  >
                    {key.charAt(0).toUpperCase() + key.slice(1)}
                  </DropdownMenuCheckboxItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>

        {/* Bulk actions bar */}
        {selectedNodes.length > 0 && (
          <div className="flex items-center justify-between rounded-xl bg-primary/5 border border-primary/20 px-4 py-3 animate-fade-in">
            <span className="text-sm font-medium text-foreground">
              {selectedNodes.length} node{selectedNodes.length > 1 ? 's' : ''} selected
            </span>
            <div className="flex items-center gap-2">
              <Button 
                variant="secondary" 
                size="sm" 
                className="h-8 gap-2"
                onClick={() => setBulkAction('probe')}
              >
                <RefreshCw className="h-3.5 w-3.5" />
                Probe
              </Button>
              <Button 
                variant="secondary" 
                size="sm" 
                className="h-8 gap-2"
                onClick={() => setBulkAction('blacklist')}
              >
                <Ban className="h-3.5 w-3.5" />
                Blacklist
              </Button>
              <Button 
                variant="secondary" 
                size="sm" 
                className="h-8 gap-2"
                onClick={() => setBulkAction('enable')}
              >
                <Power className="h-3.5 w-3.5" />
                Enable
              </Button>
              <Button 
                variant="destructive" 
                size="sm" 
                className="h-8 gap-2"
                onClick={() => setBulkAction('remove')}
              >
                <Trash2 className="h-3.5 w-3.5" />
                Remove
              </Button>
              <Button
                variant="ghost"
                size="sm"
                className="h-8 ml-2"
                onClick={() => setSelectedNodes([])}
              >
                Clear selection
              </Button>
            </div>
          </div>
        )}

        {/* Status summary */}
        <div className="flex items-center gap-4">
          {(['healthy', 'pending', 'unavailable', 'blacklisted'] as NodeStatus[]).map(
            (status) => {
              const count = mockNodes.filter((n) => n.status === status).length
              return (
                <button
                  key={status}
                  onClick={() => {
                    setSelectedStatus(selectedStatus === status ? 'all' : status)
                    setCurrentPage(1)
                  }}
                  className={cn(
                    'flex items-center gap-2 rounded-lg border border-border px-3 py-2 transition-all',
                    selectedStatus === status
                      ? 'border-primary bg-primary/5'
                      : 'hover:bg-muted/50'
                  )}
                >
                  <StatusBadge status={status} showLabel={false} size="sm" />
                  <span className="text-sm font-medium text-foreground">{count}</span>
                  <span className="text-xs text-muted-foreground capitalize">
                    {status}
                  </span>
                </button>
              )
            }
          )}
        </div>

        {/* Table */}
        <NodesTable
          nodes={paginatedNodes}
          selectedNodes={selectedNodes}
          onSelectNode={handleSelectNode}
          onSelectAll={handleSelectAll}
          onNodeClick={handleNodeClick}
          sortColumn={sortColumn}
          sortDirection={sortDirection}
          onSort={handleSort}
        />

        {/* Pagination */}
        {filteredNodes.length > 0 && (
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2 text-sm text-muted-foreground">
              <span>Rows per page:</span>
              <Select value={pageSize.toString()} onValueChange={(v) => { setPageSize(Number(v)); setCurrentPage(1) }}>
                <SelectTrigger className="h-8 w-[70px]">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {PAGE_SIZE_OPTIONS.map((size) => (
                    <SelectItem key={size} value={size.toString()}>
                      {size}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <span className="ml-4">
                {(currentPage - 1) * pageSize + 1}-{Math.min(currentPage * pageSize, filteredNodes.length)} of {filteredNodes.length}
              </span>
            </div>
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="icon"
                className="h-8 w-8"
                onClick={() => setCurrentPage(p => Math.max(1, p - 1))}
                disabled={currentPage === 1}
              >
                <ChevronLeft className="h-4 w-4" />
              </Button>
              <span className="text-sm text-muted-foreground">
                Page {currentPage} of {totalPages}
              </span>
              <Button
                variant="outline"
                size="icon"
                className="h-8 w-8"
                onClick={() => setCurrentPage(p => Math.min(totalPages, p + 1))}
                disabled={currentPage === totalPages}
              >
                <ChevronRight className="h-4 w-4" />
              </Button>
            </div>
          </div>
        )}

        {/* Empty state */}
        {filteredNodes.length === 0 && (
          <div className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-border py-16">
            <div className="flex h-12 w-12 items-center justify-center rounded-full bg-muted">
              <Filter className="h-6 w-6 text-muted-foreground" />
            </div>
            <p className="mt-4 text-sm font-medium text-foreground">No nodes found</p>
            <p className="mt-1 text-sm text-muted-foreground">
              Try adjusting your filters
            </p>
            <Button variant="outline" size="sm" className="mt-4" onClick={clearFilters}>
              Clear filters
            </Button>
          </div>
        )}
      </div>

      {/* Node detail drawer */}
      <NodeDrawer
        node={selectedNode}
        open={drawerOpen}
        onClose={() => setDrawerOpen(false)}
      />
      
      {/* Bulk action confirmation */}
      <AlertDialog open={!!bulkAction} onOpenChange={(open) => !open && setBulkAction(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {bulkAction === 'probe' && 'Batch Probe Nodes'}
              {bulkAction === 'blacklist' && 'Blacklist Nodes'}
              {bulkAction === 'remove' && 'Remove Nodes'}
              {bulkAction === 'enable' && 'Enable Nodes'}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {bulkAction === 'probe' && `This will probe ${selectedNodes.length} selected nodes to check their availability.`}
              {bulkAction === 'blacklist' && `Are you sure you want to blacklist ${selectedNodes.length} nodes? They will no longer be used for connections.`}
              {bulkAction === 'remove' && `Are you sure you want to remove ${selectedNodes.length} nodes? This action cannot be undone.`}
              {bulkAction === 'enable' && `This will enable ${selectedNodes.length} selected nodes and make them available for connections.`}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={bulkLoading}>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={executeBulkAction} disabled={bulkLoading}>
              {bulkLoading ? (
                <>
                  <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                  Processing...
                </>
              ) : (
                'Confirm'
              )}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </AppShell>
  )
}
