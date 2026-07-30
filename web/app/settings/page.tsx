'use client'

import { useState, useEffect, useCallback } from 'react'
import { AppShell } from '@/components/app-shell'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { Slider } from '@/components/ui/slider'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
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
import { cn } from '@/lib/utils'
import { toast } from 'sonner'
import { api, ApiError } from '@/lib/api'
import { Settings as SettingsType } from '@/lib/types'
import {
  Settings,
  Server,
  Network,
  Layers,
  Shield,
  RefreshCw,
  Globe,
  Save,
  RotateCcw,
  AlertTriangle,
  Info,
  CheckCircle,
  Loader2,
  X,
  AlertCircle,
} from 'lucide-react'

interface SettingsSectionProps {
  icon: React.ElementType
  title: string
  description: string
  children: React.ReactNode
  needsReload?: boolean
  onReset?: () => void
}

interface ValidationError {
  field: string
  message: string
}

function SettingsSection({
  icon: Icon,
  title,
  description,
  children,
  needsReload,
  onReset,
}: SettingsSectionProps) {
  return (
    <div className="rounded-2xl border border-border bg-card">
      <div className="flex items-start justify-between border-b border-border p-5">
        <div className="flex items-start gap-4">
          <div className="flex h-10 w-10 items-center justify-center rounded-lg bg-muted">
            <Icon className="h-5 w-5 text-muted-foreground" />
          </div>
          <div>
            <h3 className="text-sm font-semibold text-foreground">{title}</h3>
            <p className="mt-0.5 text-xs text-muted-foreground">{description}</p>
          </div>
        </div>
        <div className="flex items-center gap-2">
          {needsReload && (
            <span className="flex items-center gap-1.5 rounded-full bg-status-pending/10 px-2.5 py-1 text-[10px] font-medium text-status-pending">
              <AlertTriangle className="h-3 w-3" />
              Requires reload
            </span>
          )}
          {onReset && (
            <Button variant="ghost" size="sm" className="h-7 text-xs" onClick={onReset}>
              <RotateCcw className="mr-1 h-3 w-3" />
              Reset
            </Button>
          )}
        </div>
      </div>
      <div className="p-5">{children}</div>
    </div>
  )
}

interface SettingRowProps {
  label: string
  description?: string
  recommended?: string
  error?: string
  children: React.ReactNode
}

function SettingRow({ label, description, recommended, error, children }: SettingRowProps) {
  return (
    <div className="flex items-start justify-between gap-8 py-4 border-b border-border last:border-0">
      <div className="space-y-1">
        <label className="text-sm font-medium text-foreground">{label}</label>
        {description && (
          <p className="text-xs text-muted-foreground">{description}</p>
        )}
        {recommended && (
          <p className="flex items-center gap-1 text-xs text-primary">
            <Info className="h-3 w-3" />
            Recommended: {recommended}
          </p>
        )}
        {error && (
          <p className="flex items-center gap-1 text-xs text-destructive">
            <AlertCircle className="h-3 w-3" />
            {error}
          </p>
        )}
      </div>
      <div className="shrink-0">{children}</div>
    </div>
  )
}

// Initial settings values
const initialSettings = {
  systemName: 'Easy Proxies',
  logLevel: 'info',
  enableMetrics: true,
  httpPort: '8080',
  socksPort: '1080',
  bindAddress: '127.0.0.1',
  allowLan: false,
  enableMultiPort: false,
  portRangeStart: '10000',
  portRangeEnd: '10100',
  strategy: 'round-robin',
  maxRetries: [3],
  retryDelay: [1000],
  healthCheckInterval: '60',
  healthCheckTimeout: '10',
  unhealthyThreshold: [3],
  autoBlacklist: true,
  autoRefresh: true,
  refreshInterval: '6',
  refreshOnStartup: true,
  enableGeoIP: true,
  geoIPDatabase: 'maxmind',
  preferredRegions: 'Asia Pacific',
}

// Map the backend Settings JSON (numbers) to the form's mixed string/array shape.
type FormSettings = typeof initialSettings
function mapConfigToForm(cfg: Partial<SettingsType>): FormSettings {
  const num = (v: unknown, fallback: number) =>
    typeof v === 'number' && Number.isFinite(v) ? v : fallback
  return {
    systemName: cfg.systemName ?? initialSettings.systemName,
    logLevel: (cfg.logLevel as FormSettings['logLevel']) ?? initialSettings.logLevel,
    enableMetrics: cfg.enableMetrics ?? initialSettings.enableMetrics,
    httpPort: String(num(cfg.httpPort, 8080)),
    socksPort: String(num(cfg.socksPort, 1080)),
    bindAddress: cfg.bindAddress ?? initialSettings.bindAddress,
    allowLan: cfg.allowLan ?? initialSettings.allowLan,
    enableMultiPort: cfg.enableMultiPort ?? initialSettings.enableMultiPort,
    portRangeStart: String(num(cfg.portRangeStart, 10000)),
    portRangeEnd: String(num(cfg.portRangeEnd, 10100)),
    strategy: (cfg.strategy as FormSettings['strategy']) ?? initialSettings.strategy,
    maxRetries: [num(cfg.maxRetries, 3)],
    retryDelay: [num(cfg.retryDelay, 1000)],
    healthCheckInterval: String(num(cfg.healthCheckInterval, 60)),
    healthCheckTimeout: String(num(cfg.healthCheckTimeout, 10)),
    unhealthyThreshold: [num(cfg.unhealthyThreshold, 3)],
    autoBlacklist: cfg.autoBlacklist ?? initialSettings.autoBlacklist,
    autoRefresh: cfg.autoRefresh ?? initialSettings.autoRefresh,
    refreshInterval: String(num(cfg.refreshInterval, 6)),
    refreshOnStartup: cfg.refreshOnStartup ?? initialSettings.refreshOnStartup,
    enableGeoIP: cfg.enableGeoIP ?? initialSettings.enableGeoIP,
    geoIPDatabase: (cfg.geoIPDatabase as FormSettings['geoIPDatabase']) ?? initialSettings.geoIPDatabase,
    preferredRegions: cfg.preferredRegions ?? initialSettings.preferredRegions,
  }
}

// Map the form back to the contract Settings JSON (numbers where required).
function mapFormToConfig(s: FormSettings): SettingsType {
  return {
    systemName: s.systemName,
    logLevel: s.logLevel,
    enableMetrics: s.enableMetrics,
    httpPort: parseInt(s.httpPort) || 0,
    socksPort: parseInt(s.socksPort) || 0,
    bindAddress: s.bindAddress,
    allowLan: s.allowLan,
    enableMultiPort: s.enableMultiPort,
    portRangeStart: parseInt(s.portRangeStart) || 0,
    portRangeEnd: parseInt(s.portRangeEnd) || 0,
    strategy: s.strategy,
    maxRetries: s.maxRetries[0] ?? 0,
    retryDelay: s.retryDelay[0] ?? 0,
    healthCheckInterval: parseInt(s.healthCheckInterval) || 0,
    healthCheckTimeout: parseInt(s.healthCheckTimeout) || 0,
    unhealthyThreshold: s.unhealthyThreshold[0] ?? 1,
    autoBlacklist: s.autoBlacklist,
    autoRefresh: s.autoRefresh,
    refreshInterval: parseInt(s.refreshInterval) || 0,
    refreshOnStartup: s.refreshOnStartup,
    enableGeoIP: s.enableGeoIP,
    geoIPDatabase: s.geoIPDatabase,
    preferredRegions: s.preferredRegions,
  }
}

export default function SettingsPage() {
  const [isSaving, setIsSaving] = useState(false)
  const [isLoading, setIsLoading] = useState(true)
  const [saveSuccess, setSaveSuccess] = useState(false)
  const [showUnsavedDialog, setShowUnsavedDialog] = useState(false)
  const [pendingNavigation, setPendingNavigation] = useState<string | null>(null)
  const [validationErrors, setValidationErrors] = useState<ValidationError[]>([])
  const [changedFields, setChangedFields] = useState<Set<string>>(new Set())
  const [requiresReload, setRequiresReload] = useState(false)
  const [isReloading, setIsReloading] = useState(false)

  // Settings state
  const [settings, setSettings] = useState(initialSettings)
  // The baseline loaded from the backend — used to compute "changed" fields.
  const [baseline, setBaseline] = useState<typeof initialSettings | null>(null)

  // Track if there are unsaved changes (relative to the loaded baseline).
  const hasChanges = changedFields.size > 0

  // Load settings from the backend on mount.
  useEffect(() => {
    let mounted = true
    api.config
      .get()
      .then((cfg) => {
        if (!mounted) return
        const mapped = mapConfigToForm(cfg)
        setSettings(mapped)
        setBaseline(mapped)
        setChangedFields(new Set())
        setRequiresReload(false)
      })
      .catch((err) => {
        const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Failed to load settings'
        toast.error('Failed to load settings', { description: msg })
      })
      .finally(() => {
        if (mounted) setIsLoading(false)
      })
    return () => {
      mounted = false
    }
  }, [])

  // Helper to update settings and track changes relative to baseline.
  const updateSetting = useCallback(<K extends keyof typeof initialSettings>(
    key: K,
    value: typeof initialSettings[K]
  ) => {
    setSettings((prev) => ({ ...prev, [key]: value }))

    const base = baseline ? baseline[key] : initialSettings[key]
    const changed = JSON.stringify(value) !== JSON.stringify(base)

    setChangedFields((prev) => {
      const newSet = new Set(prev)
      if (changed) {
        newSet.add(key)
      } else {
        newSet.delete(key)
      }
      return newSet
    })

    setValidationErrors((prev) => prev.filter((e) => e.field !== key))
  }, [baseline])

  // Warn before leaving with unsaved changes
  useEffect(() => {
    const handleBeforeUnload = (e: BeforeUnloadEvent) => {
      if (hasChanges) {
        e.preventDefault()
        e.returnValue = ''
      }
    }
    
    window.addEventListener('beforeunload', handleBeforeUnload)
    return () => window.removeEventListener('beforeunload', handleBeforeUnload)
  }, [hasChanges])

  const validateSettings = (): boolean => {
    const errors: ValidationError[] = []
    
    // Port validation
    const httpPort = parseInt(settings.httpPort)
    if (isNaN(httpPort) || httpPort < 1 || httpPort > 65535) {
      errors.push({ field: 'httpPort', message: 'Port must be between 1 and 65535' })
    }
    
    const socksPort = parseInt(settings.socksPort)
    if (isNaN(socksPort) || socksPort < 1 || socksPort > 65535) {
      errors.push({ field: 'socksPort', message: 'Port must be between 1 and 65535' })
    }
    
    if (httpPort === socksPort) {
      errors.push({ field: 'socksPort', message: 'Cannot be same as HTTP port' })
    }
    
    // Multi-port validation
    if (settings.enableMultiPort) {
      const start = parseInt(settings.portRangeStart)
      const end = parseInt(settings.portRangeEnd)
      
      if (isNaN(start) || start < 1024 || start > 65535) {
        errors.push({ field: 'portRangeStart', message: 'Must be between 1024 and 65535' })
      }
      if (isNaN(end) || end < 1024 || end > 65535) {
        errors.push({ field: 'portRangeEnd', message: 'Must be between 1024 and 65535' })
      }
      if (start >= end) {
        errors.push({ field: 'portRangeEnd', message: 'Must be greater than start port' })
      }
    }
    
    // Interval validation
    const healthInterval = parseInt(settings.healthCheckInterval)
    if (isNaN(healthInterval) || healthInterval < 10 || healthInterval > 3600) {
      errors.push({ field: 'healthCheckInterval', message: 'Must be between 10 and 3600 seconds' })
    }
    
    const timeout = parseInt(settings.healthCheckTimeout)
    if (isNaN(timeout) || timeout < 1 || timeout > 60) {
      errors.push({ field: 'healthCheckTimeout', message: 'Must be between 1 and 60 seconds' })
    }
    
    if (timeout >= healthInterval) {
      errors.push({ field: 'healthCheckTimeout', message: 'Must be less than check interval' })
    }
    
    setValidationErrors(errors)
    return errors.length === 0
  }

  const getFieldError = (field: string): string | undefined => {
    return validationErrors.find(e => e.field === field)?.message
  }

  const handleSave = async () => {
    if (!validateSettings()) {
      toast.error('Validation failed', {
        description: `${validationErrors.length} field(s) have errors`,
      })
      return
    }

    setIsSaving(true)
    setSaveSuccess(false)

    try {
      const payload = mapFormToConfig(settings)
      const res = await api.config.save(payload)
      setRequiresReload(!!res.requiresReload)
      setBaseline(settings)
      setChangedFields(new Set())
      setSaveSuccess(true)

      const changedCount = changedFields.size
      toast.success('Settings saved', {
        description: res.requiresReload
          ? `${changedCount} setting(s) saved — reload required to apply listener changes`
          : `${changedCount} setting(s) updated successfully`,
      })
      setTimeout(() => setSaveSuccess(false), 3000)
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Save failed'
      toast.error('Save failed', { description: msg })
    } finally {
      setIsSaving(false)
    }
  }

  const handleReload = async () => {
    setIsReloading(true)
    try {
      await api.config.reload()
      setRequiresReload(false)
      toast.success('Config reloaded', {
        description: 'Listeners and scheduler restarted with new config',
      })
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Reload failed'
      toast.error('Reload failed', { description: msg })
    } finally {
      setIsReloading(false)
    }
  }

  const handleReset = () => {
    if (baseline) {
      setSettings(baseline)
      setBaseline(baseline)
    } else {
      setSettings(initialSettings)
    }
    setChangedFields(new Set())
    setValidationErrors([])
    toast.info('Settings reset', {
      description: 'All settings restored to last loaded values',
    })
  }

  const resetSection = (keys: (keyof typeof initialSettings)[]) => {
    const source = baseline || initialSettings
    const newSettings = { ...settings }
    keys.forEach((key) => {
      newSettings[key] = source[key] as any
    })
    setSettings(newSettings)

    setChangedFields((prev) => {
      const newSet = new Set(prev)
      keys.forEach((key) => newSet.delete(key))
      return newSet
    })

    toast.info('Section reset', {
      description: 'Section settings restored to loaded values',
    })
  }

  return (
    <AppShell title="Settings" subtitle="Configure system preferences">
      <div className="space-y-6 animate-fade-in">
        {/* Save bar */}
        <div className={cn(
          "sticky top-0 z-20 -mt-6 mb-6 flex items-center justify-between border-b bg-background/95 px-0 py-4 backdrop-blur-sm transition-colors",
          hasChanges ? "border-primary/30 bg-primary/5" : "border-border"
        )}>
          <div className="flex items-center gap-3">
            {hasChanges ? (
              <span className="flex items-center gap-2 text-sm text-primary">
                <AlertTriangle className="h-4 w-4" />
                {changedFields.size} unsaved change(s)
              </span>
            ) : (
              <p className="text-sm text-muted-foreground">
                Configure your proxy pool settings below
              </p>
            )}
          </div>
          <div className="flex items-center gap-3">
            {saveSuccess && (
              <span className="flex items-center gap-1.5 text-sm text-status-healthy animate-fade-in">
                <CheckCircle className="h-4 w-4" />
                Settings saved
              </span>
            )}
            {requiresReload && (
              <span className="flex items-center gap-1.5 rounded-full bg-status-pending/10 px-2.5 py-1 text-xs font-medium text-status-pending">
                <AlertTriangle className="h-3 w-3" />
                Reload required
              </span>
            )}
            {validationErrors.length > 0 && (
              <span className="flex items-center gap-1.5 text-sm text-destructive">
                <AlertCircle className="h-4 w-4" />
                {validationErrors.length} error(s)
              </span>
            )}
            <Button
              variant="outline"
              onClick={handleReload}
              className="gap-2"
              disabled={isReloading || isSaving || !requiresReload}
            >
              {isReloading ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <RefreshCw className="h-4 w-4" />
              )}
              {isReloading ? 'Reloading...' : 'Reload'}
            </Button>
            <Button variant="outline" onClick={handleReset} className="gap-2" disabled={isSaving}>
              <RotateCcw className="h-4 w-4" />
              Reset All
            </Button>
            <Button onClick={handleSave} disabled={isSaving || !hasChanges} className="gap-2">
              {isSaving ? (
                <>
                  <Loader2 className="h-4 w-4 animate-spin" />
                  Saving...
                </>
              ) : (
                <>
                  <Save className="h-4 w-4" />
                  Save Changes
                </>
              )}
            </Button>
          </div>
        </div>

        {/* Loading state */}
        {isLoading && (
          <div className="flex items-center justify-center rounded-2xl border border-border bg-card py-12">
            <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
          </div>
        )}

        {/* Validation errors summary */}
        {validationErrors.length > 0 && (
          <div className="rounded-xl border border-destructive/30 bg-destructive/5 p-4 animate-fade-in">
            <div className="flex items-start gap-3">
              <AlertCircle className="h-5 w-5 shrink-0 text-destructive" />
              <div>
                <p className="text-sm font-medium text-destructive">Please fix the following errors:</p>
                <ul className="mt-2 space-y-1">
                  {validationErrors.map((error, i) => (
                    <li key={i} className="text-xs text-muted-foreground">
                      <span className="font-medium">{error.field}:</span> {error.message}
                    </li>
                  ))}
                </ul>
              </div>
            </div>
          </div>
        )}

        {/* General */}
        <SettingsSection
          icon={Settings}
          title="General"
          description="Basic system configuration"
          onReset={() => resetSection(['systemName', 'logLevel', 'enableMetrics'])}
        >
          <SettingRow label="System Name" description="Display name for this instance">
            <Input
              value={settings.systemName}
              onChange={(e) => updateSetting('systemName', e.target.value)}
              className={cn("w-[200px]", changedFields.has('systemName') && "border-primary")}
            />
          </SettingRow>
          <SettingRow
            label="Log Level"
            description="Verbosity of system logs"
            recommended="info"
          >
            <Select value={settings.logLevel} onValueChange={(v) => updateSetting('logLevel', v)}>
              <SelectTrigger className={cn("w-[140px]", changedFields.has('logLevel') && "border-primary")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="debug">Debug</SelectItem>
                <SelectItem value="info">Info</SelectItem>
                <SelectItem value="warn">Warning</SelectItem>
                <SelectItem value="error">Error</SelectItem>
              </SelectContent>
            </Select>
          </SettingRow>
          <SettingRow label="Enable Metrics" description="Collect and display statistics">
            <Switch 
              checked={settings.enableMetrics} 
              onCheckedChange={(v) => updateSetting('enableMetrics', v)} 
            />
          </SettingRow>
        </SettingsSection>

        {/* Entry / Listener */}
        <SettingsSection
          icon={Server}
          title="Entry / Listener"
          description="Configure proxy entry points"
          needsReload
          onReset={() => resetSection(['httpPort', 'socksPort', 'bindAddress', 'allowLan'])}
        >
          <SettingRow
            label="HTTP Proxy Port"
            description="Port for HTTP/HTTPS proxy"
            recommended="8080"
            error={getFieldError('httpPort')}
          >
            <Input
              type="number"
              value={settings.httpPort}
              onChange={(e) => updateSetting('httpPort', e.target.value)}
              className={cn(
                "w-[120px]",
                changedFields.has('httpPort') && "border-primary",
                getFieldError('httpPort') && "border-destructive"
              )}
            />
          </SettingRow>
          <SettingRow
            label="SOCKS5 Port"
            description="Port for SOCKS5 proxy"
            recommended="1080"
            error={getFieldError('socksPort')}
          >
            <Input
              type="number"
              value={settings.socksPort}
              onChange={(e) => updateSetting('socksPort', e.target.value)}
              className={cn(
                "w-[120px]",
                changedFields.has('socksPort') && "border-primary",
                getFieldError('socksPort') && "border-destructive"
              )}
            />
          </SettingRow>
          <SettingRow label="Bind Address" description="Network interface to listen on">
            <Input
              value={settings.bindAddress}
              onChange={(e) => updateSetting('bindAddress', e.target.value)}
              className={cn("w-[160px] font-mono", changedFields.has('bindAddress') && "border-primary")}
            />
          </SettingRow>
          <SettingRow label="Allow LAN" description="Allow connections from local network">
            <Switch 
              checked={settings.allowLan} 
              onCheckedChange={(v) => updateSetting('allowLan', v)} 
            />
          </SettingRow>
        </SettingsSection>

        {/* Multi-port Mode */}
        <SettingsSection
          icon={Network}
          title="Multi-port Mode"
          description="Assign different ports to different nodes"
          needsReload
          onReset={() => resetSection(['enableMultiPort', 'portRangeStart', 'portRangeEnd'])}
        >
          <SettingRow
            label="Enable Multi-port"
            description="Each node gets a dedicated port"
          >
            <Switch 
              checked={settings.enableMultiPort} 
              onCheckedChange={(v) => updateSetting('enableMultiPort', v)} 
            />
          </SettingRow>
          {settings.enableMultiPort && (
            <>
              <SettingRow 
                label="Port Range Start" 
                description="First port in range"
                error={getFieldError('portRangeStart')}
              >
                <Input
                  type="number"
                  value={settings.portRangeStart}
                  onChange={(e) => updateSetting('portRangeStart', e.target.value)}
                  className={cn(
                    "w-[120px]",
                    changedFields.has('portRangeStart') && "border-primary",
                    getFieldError('portRangeStart') && "border-destructive"
                  )}
                />
              </SettingRow>
              <SettingRow 
                label="Port Range End" 
                description="Last port in range"
                error={getFieldError('portRangeEnd')}
              >
                <Input
                  type="number"
                  value={settings.portRangeEnd}
                  onChange={(e) => updateSetting('portRangeEnd', e.target.value)}
                  className={cn(
                    "w-[120px]",
                    changedFields.has('portRangeEnd') && "border-primary",
                    getFieldError('portRangeEnd') && "border-destructive"
                  )}
                />
              </SettingRow>
            </>
          )}
        </SettingsSection>

        {/* Pool Strategy */}
        <SettingsSection
          icon={Layers}
          title="Pool Strategy"
          description="How requests are distributed across nodes"
          onReset={() => resetSection(['strategy', 'maxRetries', 'retryDelay'])}
        >
          <SettingRow
            label="Load Balancing Strategy"
            description="Algorithm for node selection"
            recommended="round-robin"
          >
            <Select value={settings.strategy} onValueChange={(v) => updateSetting('strategy', v)}>
              <SelectTrigger className={cn("w-[180px]", changedFields.has('strategy') && "border-primary")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="round-robin">Round Robin</SelectItem>
                <SelectItem value="random">Random</SelectItem>
                <SelectItem value="least-latency">Least Latency</SelectItem>
                <SelectItem value="least-connections">Least Connections</SelectItem>
                <SelectItem value="weighted">Weighted</SelectItem>
              </SelectContent>
            </Select>
          </SettingRow>
          <SettingRow label="Max Retries" description="Maximum retry attempts on failure">
            <div className="flex items-center gap-4">
              <Slider
                value={settings.maxRetries}
                onValueChange={(v) => updateSetting('maxRetries', v)}
                min={0}
                max={10}
                step={1}
                className="w-[160px]"
              />
              <span className="w-8 text-sm text-foreground">{settings.maxRetries[0]}</span>
            </div>
          </SettingRow>
          <SettingRow label="Retry Delay" description="Delay between retries (ms)">
            <div className="flex items-center gap-4">
              <Slider
                value={settings.retryDelay}
                onValueChange={(v) => updateSetting('retryDelay', v)}
                min={100}
                max={5000}
                step={100}
                className="w-[160px]"
              />
              <span className="w-16 text-sm text-foreground">{settings.retryDelay[0]}ms</span>
            </div>
          </SettingRow>
        </SettingsSection>

        {/* Health Checking */}
        <SettingsSection
          icon={Shield}
          title="Health Checking"
          description="Configure node health monitoring"
          onReset={() => resetSection(['healthCheckInterval', 'healthCheckTimeout', 'unhealthyThreshold', 'autoBlacklist'])}
        >
          <SettingRow
            label="Check Interval"
            description="Seconds between health checks"
            recommended="60"
            error={getFieldError('healthCheckInterval')}
          >
            <div className="flex items-center gap-2">
              <Input
                type="number"
                value={settings.healthCheckInterval}
                onChange={(e) => updateSetting('healthCheckInterval', e.target.value)}
                className={cn(
                  "w-[100px]",
                  changedFields.has('healthCheckInterval') && "border-primary",
                  getFieldError('healthCheckInterval') && "border-destructive"
                )}
              />
              <span className="text-sm text-muted-foreground">seconds</span>
            </div>
          </SettingRow>
          <SettingRow 
            label="Timeout" 
            description="Timeout for health check requests"
            error={getFieldError('healthCheckTimeout')}
          >
            <div className="flex items-center gap-2">
              <Input
                type="number"
                value={settings.healthCheckTimeout}
                onChange={(e) => updateSetting('healthCheckTimeout', e.target.value)}
                className={cn(
                  "w-[100px]",
                  changedFields.has('healthCheckTimeout') && "border-primary",
                  getFieldError('healthCheckTimeout') && "border-destructive"
                )}
              />
              <span className="text-sm text-muted-foreground">seconds</span>
            </div>
          </SettingRow>
          <SettingRow
            label="Unhealthy Threshold"
            description="Consecutive failures before marking unhealthy"
          >
            <div className="flex items-center gap-4">
              <Slider
                value={settings.unhealthyThreshold}
                onValueChange={(v) => updateSetting('unhealthyThreshold', v)}
                min={1}
                max={10}
                step={1}
                className="w-[160px]"
              />
              <span className="w-8 text-sm text-foreground">{settings.unhealthyThreshold[0]}</span>
            </div>
          </SettingRow>
          <SettingRow
            label="Auto Blacklist"
            description="Automatically blacklist consistently failing nodes"
          >
            <Switch 
              checked={settings.autoBlacklist} 
              onCheckedChange={(v) => updateSetting('autoBlacklist', v)} 
            />
          </SettingRow>
        </SettingsSection>

        {/* Source Refresh */}
        <SettingsSection
          icon={RefreshCw}
          title="Source Refresh"
          description="Subscription and source update settings"
          onReset={() => resetSection(['autoRefresh', 'refreshInterval', 'refreshOnStartup'])}
        >
          <SettingRow label="Auto Refresh" description="Automatically refresh sources">
            <Switch 
              checked={settings.autoRefresh} 
              onCheckedChange={(v) => updateSetting('autoRefresh', v)} 
            />
          </SettingRow>
          {settings.autoRefresh && (
            <SettingRow
              label="Refresh Interval"
              description="Hours between automatic refreshes"
              recommended="6"
            >
              <Select value={settings.refreshInterval} onValueChange={(v) => updateSetting('refreshInterval', v)}>
                <SelectTrigger className={cn("w-[140px]", changedFields.has('refreshInterval') && "border-primary")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="1">Every 1 hour</SelectItem>
                  <SelectItem value="3">Every 3 hours</SelectItem>
                  <SelectItem value="6">Every 6 hours</SelectItem>
                  <SelectItem value="12">Every 12 hours</SelectItem>
                  <SelectItem value="24">Every 24 hours</SelectItem>
                </SelectContent>
              </Select>
            </SettingRow>
          )}
          <SettingRow
            label="Refresh on Startup"
            description="Refresh all sources when system starts"
          >
            <Switch 
              checked={settings.refreshOnStartup} 
              onCheckedChange={(v) => updateSetting('refreshOnStartup', v)} 
            />
          </SettingRow>
        </SettingsSection>

        {/* GeoIP */}
        <SettingsSection
          icon={Globe}
          title="GeoIP / Region"
          description="Geographic location and region preferences"
          onReset={() => resetSection(['enableGeoIP', 'geoIPDatabase', 'preferredRegions'])}
        >
          <SettingRow
            label="Enable GeoIP"
            description="Use geographic data for node identification"
          >
            <Switch 
              checked={settings.enableGeoIP} 
              onCheckedChange={(v) => updateSetting('enableGeoIP', v)} 
            />
          </SettingRow>
          {settings.enableGeoIP && (
            <>
              <SettingRow label="GeoIP Database" description="Source for geographic data">
                <Select value={settings.geoIPDatabase} onValueChange={(v) => updateSetting('geoIPDatabase', v)}>
                  <SelectTrigger className={cn("w-[160px]", changedFields.has('geoIPDatabase') && "border-primary")}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="maxmind">MaxMind GeoLite2</SelectItem>
                    <SelectItem value="ipinfo">IPinfo</SelectItem>
                    <SelectItem value="ip2location">IP2Location</SelectItem>
                  </SelectContent>
                </Select>
              </SettingRow>
              <SettingRow
                label="Preferred Regions"
                description="Prioritize nodes from these regions"
              >
                <Select value={settings.preferredRegions} onValueChange={(v) => updateSetting('preferredRegions', v)}>
                  <SelectTrigger className={cn("w-[180px]", changedFields.has('preferredRegions') && "border-primary")}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="Asia Pacific">Asia Pacific</SelectItem>
                    <SelectItem value="Europe">Europe</SelectItem>
                    <SelectItem value="North America">North America</SelectItem>
                    <SelectItem value="Any">Any Region</SelectItem>
                  </SelectContent>
                </Select>
              </SettingRow>
            </>
          )}
        </SettingsSection>
      </div>

      {/* Unsaved changes dialog */}
      <AlertDialog open={showUnsavedDialog} onOpenChange={setShowUnsavedDialog}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Unsaved Changes</AlertDialogTitle>
            <AlertDialogDescription>
              You have unsaved changes. Are you sure you want to leave? Your changes will be lost.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel onClick={() => setPendingNavigation(null)}>
              Stay
            </AlertDialogCancel>
            <AlertDialogAction onClick={() => {
              if (pendingNavigation) {
                window.location.href = pendingNavigation
              }
            }}>
              Leave
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </AppShell>
  )
}
