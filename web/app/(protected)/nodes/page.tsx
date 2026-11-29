'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { SelectionSelect } from '@/components/selection-select'
import { SaveView } from '@/components/save-view'
import { NodeAggregation } from '@/components/nodes/node-aggregation'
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
  DropdownMenuTrigger,
  DropdownMenuCheckboxItem,
  DropdownMenuSeparator,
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
import { api, ApiError } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useSearchParams } from 'next/navigation'
import { NodeStatus, Paginated, ProxyNode, DashboardStats } from '@/lib/types'
import { cn } from '@/lib/utils'
import { toast } from 'sonner'
import { useI18n } from '@/lib/i18n'
import { useAuth } from '@/lib/auth-context'
import { useNodeView } from '@/hooks/use-node-view'
import {
  Search,
  Filter,
  RefreshCw,
  Ban,
  Trash2,
  ChevronDown,
  Columns,
  X,
  ChevronLeft,
  ChevronRight,
  Loader2,
  Power,
  PowerOff,
  Bookmark,
  Download,
} from 'lucide-react'

const protocols = ['All', 'HTTP', 'HTTPS', 'SOCKS4', 'SOCKS5', 'SS', 'VMess', 'VLESS', 'Trojan', 'TUIC', 'Hysteria2', 'AnyTLS']
const PAGE_SIZE_OPTIONS = [10, 25, 50, 100]

const DEFAULT_REGIONS = ['All', 'Asia Pacific', 'Europe', 'North America', 'Oceania', 'Other']
const statuses: ('all' | NodeStatus)[] = ['all', 'healthy', 'pending', 'unavailable', 'blacklisted', 'disabled']

// Saved filter presets
const savedFilters = [
  { id: '1', nameKey: 'nodes.presetHealthyAsia', protocol: 'All', region: 'Asia Pacific', status: 'healthy' as NodeStatus },
  { id: '2', nameKey: 'nodes.presetAllBlacklisted', protocol: 'All', region: 'All', status: 'blacklisted' as NodeStatus },
  { id: '3', nameKey: 'nodes.presetVMessEU', protocol: 'VMess', region: 'Europe', status: 'all' as const },
]

export default function NodesPage() {
  return (
    <Suspense
      fallback={
        <div className="flex min-h-screen items-center justify-center bg-background">
          <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
        </div>
      }
    >
      <NodesPageInner />
    </Suspense>
  )
}

function NodesPageInner() {
  const { role, username } = useAuth()
  const canEdit = role === 'admin' || role === 'operator'
  const searchParams = useSearchParams()
  const { t } = useI18n()
  const writtenQuery = useRef(searchParams.toString())
  const restoringQuery = useRef(false)
  const queryInt = (key: string, fallback: number) => { const value = Number(searchParams.get(key)); return Number.isSafeInteger(value) && value > 0 ? value : fallback }

  const [searchQuery, setSearchQuery] = useState(searchParams.get('search') || '')
  const [debouncedSearch, setDebouncedSearch] = useState(searchQuery)
  const [selectedProtocol, setSelectedProtocol] = useState(searchParams.get('protocol') || 'All')
  const [selectedCapability, setSelectedCapability] = useState(searchParams.get('capability') || 'all')
  const [selectedCountry, setSelectedCountry] = useState(searchParams.get('country') || '')
  const [selectedSource, setSelectedSource] = useState(searchParams.get('source') || '')
  const [selectedSourceID, setSelectedSourceID] = useState(searchParams.get('sourceId') || '')
  const [selectedBatch, setSelectedBatch] = useState(searchParams.get('batch') || '')
  const completedQuery = useRef('')
  const [selectedTier, setSelectedTier] = useState(searchParams.get('tier') || '')
  const [selectedRegion, setSelectedRegion] = useState(searchParams.get('region') || 'All')
  const [selectedStatus, setSelectedStatus] = useState<'all' | NodeStatus>(
    (searchParams.get('status') as NodeStatus) || 'all',
  )
  const [selectedNodes, setSelectedNodes] = useState<string[]>([])
  const [selectedNode, setSelectedNode] = useState<ProxyNode | null>(null)
  const [drawerOpen, setDrawerOpen] = useState(false)

  // Pagination
  const [currentPage, setCurrentPage] = useState(() => queryInt('page', 1))
  const [pageSize, setPageSize] = useState(() => PAGE_SIZE_OPTIONS.includes(queryInt('size', 25)) ? queryInt('size', 25) : 25)

  const [selectionID, setSelectionID] = useState(() => searchParams.get('selection_id') ?? '')
  const [display, setDisplay] = useState('node')

  // Sorting
  const [sortColumn, setSortColumn] = useState<string | undefined>(() => searchParams.get('sort') || undefined)
  const [sortDirection, setSortDirection] = useState<'asc' | 'desc'>(() => searchParams.get('dir') === 'desc' ? 'desc' : 'asc')

  const view = useNodeView(username)
  const visibleColumns = view.columns

  // Bulk action state
  const [bulkAction, setBulkAction] = useState<'probe' | 'blacklist' | 'remove' | 'enable' | 'disable' | 'pin' | 'unpin' | 'retain' | 'unretain' | null>(null)
  const [bulkLoading, setBulkLoading] = useState(false)

  // Stats for the status summary counts and region list.
  const statsFetch = useFetch<DashboardStats>(() => api.stats.get(), [], { pollMs: 10000 })
  const regionsFetch = useFetch<string[]>(() => api.nodes.regions(), [], { pollMs: 30000 })
  const regionOptions = useMemo(() => {
    const r = regionsFetch.data || []
    return ['All', ...r]
  }, [regionsFetch.data])

  // Build the query params the backend expects.
  const listParams = useMemo(
    () => ({
      selection_id: selectionID || undefined,
      search: debouncedSearch || undefined,
      source: selectedSource || undefined,
      sourceId: selectedSourceID || undefined,
      batch: selectedBatch || undefined,
      protocol: selectedProtocol !== 'All' ? selectedProtocol : undefined,
      capability: selectedCapability !== 'all' ? selectedCapability : undefined,
      region: selectedRegion !== 'All' ? selectedRegion : undefined,
      country: selectedCountry || undefined,
      tier: selectedTier || undefined,
      status: selectedStatus !== 'all' ? selectedStatus : undefined,
      sort: sortColumn,
      dir: sortColumn ? sortDirection : undefined,
      page: currentPage,
      size: pageSize,
    }),
    [selectionID, selectedCapability, selectedBatch, selectedSource, selectedSourceID, debouncedSearch, selectedProtocol, selectedRegion, selectedCountry, selectedTier, selectedStatus, sortColumn, sortDirection, currentPage, pageSize],
  )

  const queryKey = JSON.stringify(listParams)
  const listFetch = useFetch<Paginated<ProxyNode>>(
    async (signal) => {
      const data = await api.nodes.list(listParams, signal)
      if (!signal?.aborted) completedQuery.current = queryKey
      return data
    },
    [
      listParams.search,
      listParams.source,
      listParams.sourceId,
      listParams.batch,
      listParams.protocol,
      listParams.capability,
      listParams.region,
      listParams.country,
      listParams.tier,
      listParams.status,
      listParams.selection_id,
      listParams.sort,
      listParams.dir,
      listParams.page,
      listParams.size,
    ],
    { pollMs: 15000 },
  )

  useEffect(() => {
    if (searchQuery === debouncedSearch) return
    const timer = setTimeout(() => { setDebouncedSearch(searchQuery); setCurrentPage(1) }, 350)
    return () => clearTimeout(timer)
  }, [searchQuery, debouncedSearch])
  // Clear the row selection whenever the query (search/protocol/region/status/
  // sort/page/size) changes. Without this, checkboxes carry across pages and
  // silently target rows the user can no longer see — a bulk action would then
  // mutate nodes that are not on the current page. listParams is a memo of all
  // query inputs, so any of them changing drops the stale selection.
  useEffect(() => {
    setSelectedNodes(current => current.length ? [] : current)
  }, [listParams])

  const nodes_ = listFetch.data?.items || []
  useEffect(() => {
    if (!listFetch.data) return
    const visible = new Set(listFetch.data.items.map(node => node.id))
    setSelectedNodes(current => current.every(id => visible.has(id)) ? current : current.filter(id => visible.has(id)))
  }, [listFetch.data])
  const total = listFetch.data?.total || 0
  const totalPages = Math.max(1, Math.ceil(total / pageSize))

  useEffect(() => {
    if (completedQuery.current === queryKey && !listFetch.loading && !listFetch.error && listFetch.data && currentPage > totalPages) {
      setCurrentPage(totalPages)
    }
  }, [queryKey, listFetch.loading, listFetch.error, listFetch.data, currentPage, totalPages])

  useEffect(() => {
    const query = searchParams.toString()
    if (query === writtenQuery.current) return
    writtenQuery.current = query
    restoringQuery.current = true
    setSearchQuery(searchParams.get('search') || '')
    setDebouncedSearch(searchParams.get('search') || '')
    setSelectedProtocol(searchParams.get('protocol') || 'All')
    setSelectedCapability(searchParams.get('capability') || 'all')
    setSelectedStatus((searchParams.get('status') as NodeStatus) || 'all')
    setSelectedSource(searchParams.get('source') || '')
    setSelectedSourceID(searchParams.get('sourceId') || '')
    setSelectedBatch(searchParams.get('batch') || '')
    setSelectedCountry(searchParams.get('country') || '')
    setSelectedTier(searchParams.get('tier') || '')
    setSelectedRegion(searchParams.get('region') || 'All')
    const page = Number(searchParams.get('page'))
    const size = Number(searchParams.get('size'))
    setCurrentPage(Number.isSafeInteger(page) && page > 0 ? page : 1)
    setPageSize(PAGE_SIZE_OPTIONS.includes(size) ? size : 25)
    setSelectionID(searchParams.get('selection_id') ?? '')
    setSortColumn(searchParams.get('sort') || undefined)
    setSortDirection(searchParams.get('dir') === 'desc' ? 'desc' : 'asc')
  }, [searchParams])

  useEffect(() => {
    if (restoringQuery.current) { restoringQuery.current = false; return }
    const query = new URLSearchParams(writtenQuery.current)
    for (const [key, value] of Object.entries(listParams)) {
      if (value == null || key === 'page' && value === 1 || key === 'size' && value === 25) query.delete(key)
      else query.set(key, String(value))
    }
    const next = query.toString()
    if (next === writtenQuery.current) return
    writtenQuery.current = next
    window.history.replaceState(null, '', `${window.location.pathname}${next ? `?${next}` : ''}${window.location.hash}`)
  }, [listParams, searchParams])

  const stats = statsFetch.data
  const statusCounts: Record<string, number> = {
    healthy: stats?.healthyNodes ?? 0,
    pending: stats?.pendingNodes ?? 0,
    unavailable: stats?.unavailableNodes ?? 0,
    blacklisted: stats?.blacklistedNodes ?? 0,
    disabled: stats?.disabledNodes ?? 0,
  }

  const handleSelectNode = (id: string) => {
    setSelectedNodes((prev) =>
      prev.includes(id) ? prev.filter((n) => n !== id) : [...prev, id],
    )
  }

  const handleSelectAll = () => {
    if (nodes_.every(node => selectedNodes.includes(node.id))) {
      setSelectedNodes([])
    } else {
      setSelectedNodes(nodes_.map((n) => n.id))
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
    setSelectionID('')
    setSelectedCapability('all')
    setSearchQuery('')
    setSelectedProtocol('All')
    setSelectedRegion('All')
    setSelectedSource('')
    setSelectedSourceID('')
    setSelectedCountry('')
    setSelectedTier('')
    setSelectedStatus('all')
    setCurrentPage(1)
  }

  const applyPreset = (preset: (typeof savedFilters)[0]) => {
    setSelectionID('')
    setSelectedCapability('all')
    setSelectedProtocol(preset.protocol)
    setSelectedRegion(preset.region)
    setSelectedSource('')
    setSelectedSourceID('')
    setSelectedCountry('')
    setSelectedTier('')
    setSelectedStatus(preset.status)
    setCurrentPage(1)
  }

  const executeBulkAction = async () => {
    if (!canEdit) return
    if (!bulkAction || bulkLoading || selectedNodes.length === 0) return
    setBulkLoading(true)
    try {
      const res = await api.nodes.bulk(selectedNodes, bulkAction)
      if (res.errors?.length) {
        toast.error(t('nodes.bulkFailed'), {
          description: `${t('nodes.bulkAffected', { count: res.affected })}. ${res.errors.map((e) => `${e.id}: ${e.error}`).join('; ')}`,
        })
        setSelectedNodes(res.errors.map((e) => e.id))
      } else {
        toast.success(t('nodes.bulkCompleted'), {
          description: t('nodes.bulkAffected', { count: res.affected }),
        })
        setSelectedNodes([])
      }
      setBulkAction(null)
      listFetch.refresh()
      statsFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('nodes.actionFailed')
      toast.error(t('nodes.bulkFailed'), { description: msg })
    } finally {
      setBulkLoading(false)
    }
  }

  const hasActiveFilters =
    selectedCapability !== 'all' ||
    debouncedSearch ||
    selectedProtocol !== 'All' ||
    selectedRegion !== 'All' || !!selectedCountry || !!selectedTier || !!selectedSource || !!selectedSourceID ||
    selectedStatus !== 'all'

  // Export the currently-filtered view as CSV. We reuse the exact listParams
  // the table is built from (minus page/size, since the export streams the
  // full filtered set, not just the current page), so the downloaded file
  // matches what the operator sees. A viewer can already read every row
  // through the table, so exporting is not a privilege escalation.
  const [exporting, setExporting] = useState(false)
  const handleExportCSV = async () => {
    setExporting(true)
    try {
      const { page: _p, size: _s, ...exportParams } = listParams
      void _p
      void _s
      const csv = await api.nodes.export(exportParams)
      // `csv` is the raw text body; turn it into a download via a Blob so the
      // browser shows "save / open" instead of navigating to the CSV text.
      const blob = new Blob([csv], { type: 'text/csv;charset=utf-8' })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = 'astroxy-nodes.csv'
      document.body.appendChild(a)
      a.click()
      document.body.removeChild(a)
      URL.revokeObjectURL(url)
      toast.success(t('nodes.exportCsvDone'))
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('nodes.exportCsvFailed')
      toast.error(t('nodes.exportCsvFailed'), { description: msg })
    } finally {
      setExporting(false)
    }
  }

  const subtitle = `${total} ${t('nodes.nodesCount')}${selectedNodes.length > 0 ? ` · ${selectedNodes.length} ${t('nodes.selected')}` : ''}`

  return (
    <AppShell title={t('nav.nodes')} subtitle={subtitle}>
      <div className={cn('space-y-4', view.compact && 'table-compact')}>
        {/* Toolbar */}
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-border bg-card p-4">
          <div className="flex min-w-0 flex-wrap items-center gap-3">
            {/* Search */}
            <div className="relative">
              <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                type="search"
                placeholder={t('nodes.searchPlaceholder')}
                aria-label={t('nodes.searchPlaceholder')}
                value={searchQuery}
                onChange={(e) => {
                  setSearchQuery(e.target.value)
                }}
                className="h-9 w-[240px] pl-9"
              />
            </div>

            {/* Protocol filter */}
            <Select value={selectedProtocol} onValueChange={(v) => { setSelectedProtocol(v); setCurrentPage(1) }}>
              <SelectTrigger className="h-9 w-[120px]">
                <SelectValue placeholder={t('common.protocol')} />
              </SelectTrigger>
              <SelectContent>
                {protocols.map((protocol) => (
                  <SelectItem key={protocol} value={protocol}>
                    {protocol === 'All' ? t('common.all') : protocol}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            {/* Region filter */}
            <Select value={selectedRegion} onValueChange={(v) => { setSelectedRegion(v); setCurrentPage(1) }}>
              <SelectTrigger className="h-9 w-[140px]">
                <SelectValue placeholder={t('common.region')} />
              </SelectTrigger>
              <SelectContent>
                {regionOptions.map((region) => (
                  <SelectItem key={region} value={region}>
                    {region === 'All' ? t('common.all') : region}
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
                <SelectValue placeholder={t('common.status')} />
              </SelectTrigger>
              <SelectContent>
                {statuses.map((status) => (
                  <SelectItem key={status} value={status}>
                    {status === 'all' ? t('nodes.allStatus') : t(`status.${status}`)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            {/* Clear filters */}
            <Select value={selectedCapability} onValueChange={value => { setSelectedCapability(value); setCurrentPage(1) }}>
              <SelectTrigger className="h-9 w-[200px] max-w-full" aria-label={t('capabilities.filter')}><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{t('capabilities.all')}</SelectItem>
                <SelectItem value="probe">{t('capabilities.probe')}</SelectItem>
                <SelectItem value="forward">{t('capabilities.forward')}</SelectItem>
                {['clash', 'mihomo', 'sing-box', 'plain', 'v2ray', 'surge', 'quantumult', 'loon'].map(format => <SelectItem key={format} value={`export:${format}`}>{t('capabilities.exportFormat', { format })}</SelectItem>)}
              </SelectContent>
            </Select>
            {hasActiveFilters && (
              <Button
                variant="ghost"
                size="sm"
                className="h-9 gap-1 text-muted-foreground"
                onClick={clearFilters}
              >
                <X className="h-3 w-3" />
                {t('nodes.clear')}
              </Button>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {/* Saved Filters */}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="outline" size="sm" className="h-9 gap-2">
                  <Bookmark className="h-4 w-4" />
                  {t('nodes.presets')}
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                {savedFilters.map((preset) => (
                  <DropdownMenuItem key={preset.id} onClick={() => applyPreset(preset)}>
                    {t(preset.nameKey)}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>

            {/* Column visibility */}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="outline" size="sm" className="h-9 gap-2">
                  <Columns className="h-4 w-4" />
                  {t('nodes.columns')}
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                {Object.entries(visibleColumns).map(([key, value]) => (
                  <DropdownMenuCheckboxItem
                    key={key}
                    checked={value}
                    disabled={key === 'name'}
                    onCheckedChange={(checked) => view.setColumn(key as keyof typeof visibleColumns, checked)}
                  >
                    {t(`nodes.col_${key}`)}
                  </DropdownMenuCheckboxItem>
                ))}
                <DropdownMenuSeparator />
                <DropdownMenuCheckboxItem checked={view.compact} onCheckedChange={view.setCompact}>{t('workspace.compact')}</DropdownMenuCheckboxItem>
                <DropdownMenuItem onSelect={view.reset}>{t('workspace.resetView')}</DropdownMenuItem>
                <p className="max-w-56 px-2 py-2 text-xs text-muted-foreground">{t('workspace.viewSaved')}</p>
              </DropdownMenuContent>
            </DropdownMenu>

            <Button variant="outline" size="sm" className="h-9 gap-2" onClick={handleExportCSV} disabled={exporting}>
              {exporting ? <Loader2 className="h-4 w-4 animate-spin" /> : <Download className="h-4 w-4" />}
              {t('nodes.exportCsv')}
            </Button>

            <Button variant={sortColumn === 'pinned' ? 'secondary' : 'outline'} size="sm" className="h-9" aria-pressed={sortColumn === 'pinned'} onClick={() => { setSortColumn(sortColumn === 'pinned' ? undefined : 'pinned'); setSortDirection('asc'); setCurrentPage(1) }}>{t('assets.pinnedFirst')}</Button>
              <Button variant="outline" size="sm" className="h-9" aria-label={t('common.refresh')} onClick={() => { listFetch.refresh(); statsFetch.refresh() }}>
              <RefreshCw className={cn('h-4 w-4', listFetch.loading && 'animate-spin')} />
            </Button>
          </div>
        </div>

        {(selectedBatch || selectedCountry || selectedTier || selectedSource || selectedSourceID) && (
          <div className="flex flex-wrap items-center gap-2">
            {selectedBatch && <Button variant="secondary" size="sm" className="gap-2" aria-label={t('nodes.removeFilter', { filter: t('importPanel.batchFilter') })}
              onClick={() => { setSelectedBatch(''); setCurrentPage(1) }}>
              {t('importPanel.batchFilter')}<X className="h-3 w-3" />
            </Button>}
            {(selectedSource || selectedSourceID) && <Button variant="secondary" size="sm" className="gap-2" aria-label={t('nodes.removeFilter', { filter: t('common.source') })}
              onClick={() => { setSelectedSource(''); setSelectedSourceID(''); setCurrentPage(1) }}>
              {t('common.source')}: {selectedSource || selectedSourceID}<X className="h-3 w-3" />
            </Button>}
            {selectedCountry && (
              <Button variant="secondary" size="sm" className="gap-2" aria-label={t('nodes.removeFilter', { filter: t('common.country') })} onClick={() => { setSelectedCountry(''); setCurrentPage(1) }}>
                {t('common.country')}: {selectedCountry}
                <X className="h-3 w-3" />
              </Button>
            )}
            {selectedTier && (
              <Button variant="secondary" size="sm" className="gap-2" aria-label={t('nodes.removeFilter', { filter: t('common.tier') })} onClick={() => { setSelectedTier(''); setCurrentPage(1) }}>
                {t('common.tier')}: {t(`tier.${selectedTier}`)}
                <X className="h-3 w-3" />
              </Button>
            )}
          </div>
        )}

        {/* Bulk actions bar */}
        {canEdit && selectedNodes.length > 0 && (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl bg-primary/5 border border-primary/20 px-4 py-3 animate-fade-in">
            <span className="text-sm font-medium text-foreground">
              {selectedNodes.length === 1 ? t('nodes.selectedOne', { count: selectedNodes.length }) : t('nodes.selectedMany', { count: selectedNodes.length })}
            </span>
            <div className="flex flex-wrap items-center gap-2">
              {(['pin', 'unpin', 'retain', 'unretain'] as const).map(action => <Button key={action} variant="secondary" size="sm" onClick={() => setBulkAction(action)}>{t(`assets.${action}`)}</Button>)}
                <Button variant="secondary" size="sm" className="h-8 gap-2" onClick={() => setBulkAction('probe')}>
                <RefreshCw className="h-3.5 w-3.5" />
                {t('nodes.probe')}
              </Button>
              <Button variant="secondary" size="sm" className="h-8 gap-2" onClick={() => setBulkAction('blacklist')}>
                <Ban className="h-3.5 w-3.5" />
                {t('common.blackList')}
              </Button>
              <Button variant="secondary" size="sm" className="h-8 gap-2" onClick={() => setBulkAction('enable')}>
                <Power className="h-3.5 w-3.5" />
                {t('common.enable')}
              </Button>
              <Button variant="secondary" size="sm" className="h-8 gap-2" onClick={() => setBulkAction('disable')}>
                <PowerOff className="h-3.5 w-3.5" />
                {t('common.disable')}
              </Button>
              <Button variant="destructive" size="sm" className="h-8 gap-2" onClick={() => setBulkAction('remove')}>
                <Trash2 className="h-3.5 w-3.5" />
                {t('common.delete')}
              </Button>
              <Button variant="ghost" size="sm" className="h-8 ml-2" onClick={() => setSelectedNodes([])}>
                {t('nodes.clearSelection')}
              </Button>
            </div>
          </div>
        )}

        {/* Status summary */}
        <div className="flex flex-wrap items-center gap-2">
          {(['healthy', 'pending', 'unavailable', 'blacklisted', 'disabled'] as NodeStatus[]).map((status) => {
            const count = statusCounts[status] ?? 0
            return (
              <button
                key={status}
                aria-pressed={selectedStatus === status}
                onClick={() => {
                  setSelectedStatus(selectedStatus === status ? 'all' : status)
                  setCurrentPage(1)
                }}
                className={cn(
                  'flex items-center gap-2 rounded-lg border border-border px-3 py-2 transition-all',
                  selectedStatus === status ? 'border-primary bg-primary/5' : 'hover:bg-muted/50',
                )}
              >
                <StatusBadge status={status} showLabel={false} size="sm" />
                <span className="text-sm font-medium text-foreground">{count}</span>
                <span className="text-xs text-muted-foreground">{t(`status.${status}`)}</span>
              </button>
            )
          })}
        </div>

        <div className="flex flex-wrap items-end gap-3">
          <SelectionSelect value={selectionID} onChange={id => { setSelectionID(id); setCurrentPage(1) }} />
          {!selectedBatch && !selectionID && <SaveView spec={{ version: 1, sources: selectedSource ? [selectedSource] : [], tiers: selectedTier ? [selectedTier] : [], capability: selectedCapability !== 'all' ? selectedCapability : undefined, countries: selectedCountry ? [selectedCountry] : [], protocols: selectedProtocol !== 'All' ? [selectedProtocol.toLowerCase()] : [], regions: selectedRegion !== 'All' ? [selectedRegion] : [], sourceIds: selectedSourceID ? [selectedSourceID] : [], statuses: selectedStatus !== 'all' ? [selectedStatus] : [], search: debouncedSearch }} />}
          <label className="grid gap-1.5 text-sm">{t('aggregation.display')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" value={display} onValueChange={value => { setDisplay(value); setSelectedNodes([]) }}>{['node', 'exit', 'network', 'asn'].map(mode => <ChoiceOption key={mode} value={mode}>{t(`aggregation.${mode}`)}</ChoiceOption>)}</ChoiceSelect></label>
        </div>
        {/* Table / loading / empty */}
        <p className="text-sm text-muted-foreground">{t('capabilities.listHint')}</p>
        {display !== 'node' ? <NodeAggregation key={`${display}:${JSON.stringify(listParams)}`} params={listParams} by={display} /> : listFetch.loading ? (
          <div className="rounded-2xl border border-border bg-card p-12 flex items-center justify-center">
            <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
          </div>
        ) : listFetch.error ? (
          <div className="rounded-2xl border border-destructive/30 bg-destructive/5 p-6 text-center">
            <p className="text-sm font-medium text-destructive">{t('nodes.loadFailed')}</p>
            <p className="mt-1 text-xs text-muted-foreground">{listFetch.error}</p>
            <Button variant="outline" size="sm" className="mt-3" onClick={() => listFetch.refresh()}>
              {t('common.retry')}
            </Button>
          </div>
        ) : nodes_.length === 0 ? (
          <div className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-border py-16">
            <div className="flex h-12 w-12 items-center justify-center rounded-full bg-muted">
              <Filter className="h-6 w-6 text-muted-foreground" />
            </div>
            <p className="mt-4 text-sm font-medium text-foreground">{t(hasActiveFilters ? 'nodes.noMatchesTitle' : 'nodes.emptyTitle')}</p>
            <p className="mt-1 text-sm text-muted-foreground">{t(hasActiveFilters ? 'nodes.noMatchesDesc' : 'nodes.emptyDesc')}</p>
            {hasActiveFilters && (
              <Button variant="outline" size="sm" className="mt-4" onClick={clearFilters}>
                {t('nodes.clearFilters')}
              </Button>
            )}
          </div>
        ) : (
          <NodesTable
            readOnly={!canEdit}
            nodes={nodes_}
            selectedNodes={selectedNodes}
            onSelectNode={handleSelectNode}
            onSelectAll={handleSelectAll}
            onNodeClick={handleNodeClick}
            sortColumn={sortColumn}
            sortDirection={sortDirection}
            onSort={handleSort}
            visibleColumns={visibleColumns}
            onChanged={() => { listFetch.refresh(); statsFetch.refresh() }}
          />
        )}

        {/* Pagination */}
        {display === 'node' && total > 0 && (
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-center gap-2 text-sm text-muted-foreground">
              <span>{t('nodes.rowsPerPage')}:</span>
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
                {t('nodes.rangeOf', { from: (currentPage - 1) * pageSize + 1, to: Math.min(currentPage * pageSize, total), total })}
              </span>
            </div>
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="icon"
                className="h-8 w-8"
                onClick={() => setCurrentPage((p) => Math.max(1, p - 1))}
                aria-label={t('common.previous')}
                disabled={currentPage === 1}
              >
                <ChevronLeft className="h-4 w-4" />
              </Button>
              <span className="text-sm text-muted-foreground">
                {t('nodes.pageOf', { current: currentPage, total: totalPages })}
              </span>
              <Button
                variant="outline"
                size="icon"
                className="h-8 w-8"
                onClick={() => setCurrentPage((p) => Math.min(totalPages, p + 1))}
                aria-label={t('common.next')}
                disabled={currentPage === totalPages}
              >
                <ChevronRight className="h-4 w-4" />
              </Button>
            </div>
          </div>
        )}
      </div>

      {/* Node detail drawer */}
      <NodeDrawer
        readOnly={!canEdit}
        node={selectedNode}
        open={drawerOpen}
        onClose={() => setDrawerOpen(false)}
        onChanged={() => {
          listFetch.refresh()
          statsFetch.refresh()
        }}
      />

      {/* Bulk action confirmation */}
      <AlertDialog open={!!bulkAction} onOpenChange={(open) => { if (!open && !bulkLoading) setBulkAction(null) }}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {bulkAction && ['pin', 'unpin', 'retain', 'unretain'].includes(bulkAction) && t(`assets.${bulkAction}`)}
              {bulkAction === 'probe' && t('nodes.bulkProbeTitle')}
              {bulkAction === 'blacklist' && t('nodes.bulkBlacklistTitle')}
              {bulkAction === 'remove' && t('nodes.bulkRemoveTitle')}
              {bulkAction === 'enable' && t('nodes.bulkEnableTitle')}
              {bulkAction === 'disable' && t('nodes.bulkDisableTitle')}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {bulkAction && ['pin', 'unpin', 'retain', 'unretain'].includes(bulkAction) && t('assets.bulkHint', { count: selectedNodes.length })}
              {bulkAction === 'probe' && t('nodes.bulkProbeDesc', { count: selectedNodes.length })}
              {bulkAction === 'blacklist' && t('nodes.bulkBlacklistDesc', { count: selectedNodes.length })}
              {bulkAction === 'remove' && t('nodes.bulkRemoveDesc', { count: selectedNodes.length })}
              {bulkAction === 'enable' && t('nodes.bulkEnableDesc', { count: selectedNodes.length })}
              {bulkAction === 'disable' && t('nodes.bulkDisableDesc', { count: selectedNodes.length })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={bulkLoading}>{t('common.cancel')}</AlertDialogCancel>
            <AlertDialogAction onClick={(event) => { event.preventDefault(); void executeBulkAction() }} disabled={bulkLoading || selectedNodes.length === 0}>
              {bulkLoading ? (
                <>
                  <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                  {t('nodes.processing')}
                </>
              ) : (
                t('common.confirm')
              )}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </AppShell>
  )
}
