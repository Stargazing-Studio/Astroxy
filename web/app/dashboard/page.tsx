'use client'

import { useState, useEffect } from 'react'
import { AppShell } from '@/components/app-shell'
import { KPICard } from '@/components/dashboard/kpi-card'
import { TrafficChart } from '@/components/dashboard/traffic-chart'
import { HealthDonut } from '@/components/dashboard/health-donut'
import { RegionalChart } from '@/components/dashboard/regional-chart'
import { RecentEvents } from '@/components/dashboard/recent-events'
import { QuickActions } from '@/components/dashboard/quick-actions'
import { SourceSummary } from '@/components/dashboard/source-summary'
import { dashboardStats, formatBytes, formatSpeed, mockHealthEvents } from '@/lib/mock-data'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'
import {
  Network,
  CheckCircle,
  Ban,
  Clock,
  ArrowUpRight,
  ArrowDownRight,
  AlertTriangle,
  X,
  RefreshCw,
} from 'lucide-react'

// System health banner component
function SystemHealthBanner() {
  const [isVisible, setIsVisible] = useState(true)
  
  const criticalEvents = mockHealthEvents.filter(e => 
    e.type === 'unhealthy' || e.type === 'blacklisted'
  ).slice(0, 2)
  
  const hasIssues = criticalEvents.length > 0

  if (!isVisible || !hasIssues) return null

  return (
    <div className="mb-6 animate-slide-up">
      <div className="flex items-center justify-between rounded-2xl border border-status-pending/30 bg-status-pending/5 px-4 py-3">
        <div className="flex items-center gap-3">
          <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-status-pending/10">
            <AlertTriangle className="h-4 w-4 text-status-pending" />
          </div>
          <div>
            <p className="text-sm font-medium text-foreground">
              {criticalEvents.length} node{criticalEvents.length > 1 ? 's' : ''} require attention
            </p>
            <p className="text-xs text-muted-foreground">
              {criticalEvents.map(e => e.nodeName).join(', ')}
            </p>
          </div>
        </div>
        <div className="flex items-center gap-2">
          <Button variant="ghost" size="sm" className="h-8 text-xs" asChild>
            <a href="/nodes?status=unhealthy">View Issues</a>
          </Button>
          <Button 
            variant="ghost" 
            size="icon" 
            className="h-8 w-8" 
            onClick={() => setIsVisible(false)}
          >
            <X className="h-4 w-4" />
          </Button>
        </div>
      </div>
    </div>
  )
}

// Last updated indicator
function LastUpdated() {
  const [lastUpdate, setLastUpdate] = useState<string | null>(null)
  const [isRefreshing, setIsRefreshing] = useState(false)

  // Only set time on client side to avoid hydration mismatch
  useEffect(() => {
    setLastUpdate(new Date().toLocaleTimeString('en-US', {
      hour: '2-digit',
      minute: '2-digit',
    }))
  }, [])

  const handleRefresh = () => {
    setIsRefreshing(true)
    setTimeout(() => {
      setLastUpdate(new Date().toLocaleTimeString('en-US', {
        hour: '2-digit',
        minute: '2-digit',
      }))
      setIsRefreshing(false)
    }, 1500)
  }

  return (
    <div className="flex items-center gap-2 text-xs text-muted-foreground">
      <span>Last updated: {lastUpdate ?? '--:--'}</span>
      <button
        onClick={handleRefresh}
        disabled={isRefreshing}
        className="p-1 rounded hover:bg-muted transition-colors disabled:opacity-50"
      >
        <RefreshCw className={cn('h-3 w-3', isRefreshing && 'animate-spin')} />
      </button>
    </div>
  )
}

export default function DashboardPage() {
  return (
    <AppShell title="Dashboard" subtitle="System overview">
      <div className="space-y-6">
        {/* System health banner */}
        <SystemHealthBanner />

        {/* Header with last updated */}
        <div className="flex items-center justify-between">
          <div />
          <LastUpdated />
        </div>

        {/* KPI Cards - responsive grid */}
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6 lg:gap-4">
          <div className="animate-stagger-in stagger-1">
            <KPICard
              title="Total Nodes"
              value={dashboardStats.totalNodes}
              icon={Network}
              variant="info"
              href="/nodes"
            />
          </div>
          <div className="animate-stagger-in stagger-2">
            <KPICard
              title="Healthy"
              value={dashboardStats.healthyNodes}
              icon={CheckCircle}
              variant="healthy"
              trend={{ value: 5.2, isPositive: true }}
              href="/nodes?status=healthy"
            />
          </div>
          <div className="animate-stagger-in stagger-3">
            <KPICard
              title="Blacklisted"
              value={dashboardStats.blacklistedNodes}
              icon={Ban}
              variant="danger"
              href="/nodes?status=blacklisted"
            />
          </div>
          <div className="animate-stagger-in stagger-4">
            <KPICard
              title="Pending"
              value={dashboardStats.pendingNodes}
              icon={Clock}
              variant="warning"
              href="/nodes?status=pending"
            />
          </div>
          <div className="animate-stagger-in stagger-5">
            <KPICard
              title="Upload"
              value={formatSpeed(dashboardStats.currentUploadSpeed)}
              subtitle={formatBytes(dashboardStats.totalUpload)}
              icon={ArrowUpRight}
              variant="default"
              href="/diagnostics"
            />
          </div>
          <div className="animate-stagger-in stagger-6">
            <KPICard
              title="Download"
              value={formatSpeed(dashboardStats.currentDownloadSpeed)}
              subtitle={formatBytes(dashboardStats.totalDownload)}
              icon={ArrowDownRight}
              variant="default"
              href="/diagnostics"
            />
          </div>
        </div>

        {/* Main content - 2 rows layout */}
        <div className="space-y-6">
          {/* Row 1: Traffic Chart + Quick Actions */}
          <div className="grid grid-cols-1 gap-6 lg:grid-cols-5">
            <div className="lg:col-span-3 animate-stagger-in stagger-2">
              <TrafficChart />
            </div>
            <div className="lg:col-span-2 animate-stagger-in stagger-3">
              <QuickActions />
            </div>
          </div>

          {/* Row 2: Health + Regional + Source Summary */}
          <div className="grid grid-cols-1 gap-6 md:grid-cols-2 lg:grid-cols-4">
            <div className="animate-stagger-in stagger-4">
              <HealthDonut />
            </div>
            <div className="animate-stagger-in stagger-5">
              <RegionalChart />
            </div>
            <div className="md:col-span-2 lg:col-span-2 animate-stagger-in stagger-6">
              <SourceSummary />
            </div>
          </div>

          {/* Row 3: Recent Events - full width */}
          <div className="animate-stagger-in stagger-6">
            <RecentEvents />
          </div>
        </div>
      </div>
    </AppShell>
  )
}
