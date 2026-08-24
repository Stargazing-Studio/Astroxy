'use client'

import { useState, useEffect, useCallback, useRef } from 'react'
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
import { Settings as SettingsType, LogLevelSetting, Strategy, GeoIPDatabase, APIKeyConfig } from '@/lib/types'
import { useI18n } from '@/lib/i18n'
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
  Key,
  Plus,
  Trash2,
  Eye,
  EyeOff,
  Send,
  Download,
  Upload,
  FileWarning,
  Database,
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
  const { t } = useI18n()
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
              {t('settings.requiresReload')}
            </span>
          )}
          {onReset && (
            <Button variant="ghost" size="sm" className="h-7 text-xs" onClick={onReset}>
              <RotateCcw className="mr-1 h-3 w-3" />
              {t('settings.reset')}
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
  const { t } = useI18n()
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
            {t('settings.recommended', { value: recommended })}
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
  systemName: 'Astroxy',
  logLevel: 'info',
  enableMetrics: true,
  mode: 'proxy',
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
    mode: (cfg.mode as FormSettings['mode']) || initialSettings.mode,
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
    logLevel: s.logLevel as LogLevelSetting,
    enableMetrics: s.enableMetrics,
    mode: s.mode,
    httpPort: parseInt(s.httpPort) || 0,
    socksPort: parseInt(s.socksPort) || 0,
    bindAddress: s.bindAddress,
    allowLan: s.allowLan,
    enableMultiPort: s.enableMultiPort,
    portRangeStart: parseInt(s.portRangeStart) || 0,
    portRangeEnd: parseInt(s.portRangeEnd) || 0,
    strategy: s.strategy as Strategy,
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
    geoIPDatabase: s.geoIPDatabase as GeoIPDatabase,
    preferredRegions: s.preferredRegions,
  }
}

export default function SettingsPage() {
  const { t } = useI18n()
  const [isSaving, setIsSaving] = useState(false)
  const [isLoading, setIsLoading] = useState(true)
  const [saveSuccess, setSaveSuccess] = useState(false)
  const [showUnsavedDialog, setShowUnsavedDialog] = useState(false)
  const [pendingNavigation, setPendingNavigation] = useState<string | null>(null)
  const [validationErrors, setValidationErrors] = useState<ValidationError[]>([])
  const [changedFields, setChangedFields] = useState<Set<string>>(new Set())
  const [requiresReload, setRequiresReload] = useState(false)
  const [isReloading, setIsReloading] = useState(false)

  // API Keys (entry keys) — loaded separately via /api/entry/keys.
  const [apiKeys, setApiKeys] = useState<APIKeyConfig[]>([])
  const [apiKeysLoading, setApiKeysLoading] = useState(true)
  const [newKeyName, setNewKeyName] = useState('')
  const [newKeyKey, setNewKeyKey] = useState('')
  const [addingKey, setAddingKey] = useState(false)
  const [revealedKeys, setRevealedKeys] = useState<Set<string>>(new Set())

  // Config import/export (G3). exporting downloads the full config YAML
  // (secrets redacted by default); importing replaces the live config from a
  // chosen YAML file. Both are admin-only on the backend.
  const [exporting, setExporting] = useState(false)
  const [importing, setImporting] = useState(false)
  const [showImportDialog, setShowImportDialog] = useState(false)
  const [pendingImport, setPendingImport] = useState<string | null>(null)
  const [pendingImportName, setPendingImportName] = useState<string>('')
  const fileInputRef = useRef<HTMLInputElement>(null)

  // Confirm dialogs for destructive actions that previously used the native
  // window.confirm(). The API key delete tracks which key is being removed;
  // the export-with-secrets confirm gates the includeSecrets=true path.
  const [showApiKeyDeleteDialog, setShowApiKeyDeleteDialog] = useState(false)
  const [deleteKeyName, setDeleteKeyName] = useState<string | null>(null)
  const [showExportSecretsDialog, setShowExportSecretsDialog] = useState(false)

  // Backup / restore (G4). backing up downloads a full store snapshot
  // (astroxy-<ts>.db) as raw bytes; restoring wipes + replaces the live store
  // from an uploaded snapshot and is always reload-required. Both are
  // admin-only on the backend.
  const [backing, setBacking] = useState(false)
  const [restoring, setRestoring] = useState(false)
  const [showRestoreDialog, setShowRestoreDialog] = useState(false)
  const [pendingRestore, setPendingRestore] = useState<File | null>(null)
  const restoreInputRef = useRef<HTMLInputElement>(null)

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
        const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('settings.loadFailed')
        toast.error(t('settings.loadFailed'), { description: msg })
      })
      .finally(() => {
        if (mounted) setIsLoading(false)
      })
    return () => {
      mounted = false
    }
  }, [])

  // Load entry API keys on mount.
  useEffect(() => {
    let mounted = true
    api.entryKeys
      .list()
      .then((res) => {
        if (!mounted) return
        setApiKeys(res.keys ?? [])
      })
      .catch(() => {
        // Entry keys endpoint may be unavailable in some deployments.
      })
      .finally(() => {
        if (mounted) setApiKeysLoading(false)
      })
    return () => {
      mounted = false
    }
  }, [])

  const handleAddKey = async () => {
    const name = newKeyName.trim()
    const key = newKeyKey.trim()
    if (!name || !key) return
    setAddingKey(true)
    try {
      const created = await api.entryKeys.create({ name, key })
      setApiKeys((prev) => [...prev.filter((k) => k.name !== name), created])
      setNewKeyName('')
      setNewKeyKey('')
      toast.success(t('settings.apiKeyAddedTitle'), {
        description: t('settings.apiKeyAddedDesc'),
      })
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : t('settings.apiKeyAddFailed')
      toast.error(t('settings.apiKeyAddFailed'), { description: msg })
    } finally {
      setAddingKey(false)
    }
  }

  const handleDeleteKey = async (name: string) => {
    try {
      await api.entryKeys.remove(name)
      setApiKeys((prev) => prev.filter((k) => k.name !== name))
      setRevealedKeys((prev) => {
        const next = new Set(prev)
        next.delete(name)
        return next
      })
      toast.success(t('settings.apiKeyDeletedTitle'), {
        description: t('settings.apiKeyDeletedDesc'),
      })
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : t('settings.apiKeyDeleteFailed')
      toast.error(t('settings.apiKeyDeleteFailed'), { description: msg })
    }
  }

  const toggleKeyReveal = (name: string) => {
    setRevealedKeys((prev) => {
      const next = new Set(prev)
      if (next.has(name)) {
        next.delete(name)
      } else {
        next.add(name)
      }
      return next
    })
  }

  // handleExportConfig downloads the live config as YAML. Secrets are
  // redacted on the server unless the operator opts in via the confirm
  // dialog (includeSecrets=true), which is the safer default for a file that
  // often gets shared or stashed in version control.
  const handleExportConfig = async (includeSecrets: boolean) => {
    setExporting(true)
    try {
      const yaml = await api.config.export(includeSecrets)
      const blob = new Blob([yaml], { type: 'text/yaml;charset=utf-8' })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = 'config.yaml'
      document.body.appendChild(a)
      a.click()
      document.body.removeChild(a)
      URL.revokeObjectURL(url)
      toast.success(t('settings.configExportDone'), {
        description: includeSecrets
          ? t('settings.configExportSecretsDesc')
          : t('settings.configExportRedactedDesc'),
      })
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('settings.configExportFailed')
      toast.error(t('settings.configExportFailed'), { description: msg })
    } finally {
      setExporting(false)
    }
  }

  // handlePickImport reads the chosen YAML file into memory and opens a
  // confirm dialog before sending it to the server. Import replaces the ENTIRE
  // live config, so we require explicit confirmation.
  const handlePickImport = () => {
    fileInputRef.current?.click()
  }

  const handleImportFileChosen = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    // Always reset the input so picking the same file twice re-triggers.
    e.target.value = ''
    if (!file) return
    try {
      const text = await file.text()
      setPendingImport(text)
      setPendingImportName(file.name)
      setShowImportDialog(true)
    } catch (err) {
      const msg = err instanceof Error ? err.message : t('settings.configImportFailed')
      toast.error(t('settings.configImportFailed'), { description: msg })
    }
  }

  const handleConfirmImport = async () => {
    if (pendingImport == null) return
    setImporting(true)
    try {
      const res = await api.config.import(pendingImport)
      toast.success(t('settings.configImportDone'), {
        description: res.reloadRequired
          ? t('settings.configImportReloadDesc')
          : t('settings.configImportAppliedDesc'),
      })
      // Import may have changed anything; reload the form from the server.
      api.config.get().then((cfg) => {
        const mapped = mapConfigToForm(cfg)
        setSettings(mapped)
        setBaseline(mapped)
        setChangedFields(new Set())
        setRequiresReload(false)
      })
      setShowImportDialog(false)
      setPendingImport(null)
      setPendingImportName('')
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('settings.configImportFailed')
      toast.error(t('settings.configImportFailed'), { description: msg })
    } finally {
      setImporting(false)
    }
  }

  // handleBackup downloads a full database snapshot via POST /api/backup. The
  // backend streams the store image with Content-Disposition: astroxy-<ts>.db;
  // we receive it as an ArrayBuffer and turn it into a Blob + browser download.
  const handleBackup = async () => {
    setBacking(true)
    try {
      const buf = await api.system.backup()
      const blob = new Blob([buf], { type: 'application/octet-stream' })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = `astroxy-${new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19)}.db`
      document.body.appendChild(a)
      a.click()
      document.body.removeChild(a)
      URL.revokeObjectURL(url)
      toast.success(t('settings.backupDone'))
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('settings.backupFailed')
      toast.error(t('settings.backupFailed'), { description: msg })
    } finally {
      setBacking(false)
    }
  }

  // handlePickRestore opens the file picker for a snapshot file; the chosen
  // file is staged and a confirm dialog is shown. Restore wipes + replaces
  // the entire live database, so it requires explicit confirmation.
  const handlePickRestore = () => {
    restoreInputRef.current?.click()
  }

  const handleRestoreFileChosen = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    // Always reset the input so picking the same file twice re-triggers.
    e.target.value = ''
    if (!file) return
    setPendingRestore(file)
    setShowRestoreDialog(true)
  }

  const handleConfirmRestore = async () => {
    if (!pendingRestore) return
    setRestoring(true)
    try {
      const res = await api.system.restore(pendingRestore)
      toast.success(t('settings.restoreDone'), {
        description: res.reloadRequired
          ? t('settings.restoreReloadDesc')
          : undefined,
      })
      setShowRestoreDialog(false)
      setPendingRestore(null)
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('settings.restoreFailed')
      toast.error(t('settings.restoreFailed'), { description: msg })
    } finally {
      setRestoring(false)
    }
  }

  const isDistributor = settings.mode === 'distributor'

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
      errors.push({ field: 'httpPort', message: t('settings.errPortRange') })
    }

    const socksPort = parseInt(settings.socksPort)
    if (isNaN(socksPort) || socksPort < 1 || socksPort > 65535) {
      errors.push({ field: 'socksPort', message: t('settings.errPortRange') })
    }

    if (httpPort === socksPort) {
      errors.push({ field: 'socksPort', message: t('settings.errPortSame') })
    }

    // Multi-port validation
    if (settings.enableMultiPort) {
      const start = parseInt(settings.portRangeStart)
      const end = parseInt(settings.portRangeEnd)

      if (isNaN(start) || start < 1024 || start > 65535) {
        errors.push({ field: 'portRangeStart', message: t('settings.errPortRange1024') })
      }
      if (isNaN(end) || end < 1024 || end > 65535) {
        errors.push({ field: 'portRangeEnd', message: t('settings.errPortRange1024') })
      }
      if (start >= end) {
        errors.push({ field: 'portRangeEnd', message: t('settings.errPortEndGreater') })
      }
    }

    // Interval validation
    const healthInterval = parseInt(settings.healthCheckInterval)
    if (isNaN(healthInterval) || healthInterval < 10 || healthInterval > 3600) {
      errors.push({ field: 'healthCheckInterval', message: t('settings.errIntervalRange') })
    }

    const timeout = parseInt(settings.healthCheckTimeout)
    if (isNaN(timeout) || timeout < 1 || timeout > 60) {
      errors.push({ field: 'healthCheckTimeout', message: t('settings.errTimeoutRange') })
    }

    if (timeout >= healthInterval) {
      errors.push({ field: 'healthCheckTimeout', message: t('settings.errTimeoutLessThanInterval') })
    }
    
    setValidationErrors(errors)
    return errors.length === 0
  }

  const getFieldError = (field: string): string | undefined => {
    return validationErrors.find(e => e.field === field)?.message
  }

  const handleSave = async () => {
    if (!validateSettings()) {
      toast.error(t('settings.validationFailed'), {
        description: t('settings.validationFailedDesc', { count: validationErrors.length }),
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
      toast.success(t('settings.savedTitle'), {
        description: res.requiresReload
          ? t('settings.savedReloadDesc', { count: changedCount })
          : t('settings.savedDesc', { count: changedCount }),
      })
      setTimeout(() => setSaveSuccess(false), 3000)
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('settings.saveFailed')
      toast.error(t('settings.saveFailed'), { description: msg })
    } finally {
      setIsSaving(false)
    }
  }

  const handleReload = async () => {
    setIsReloading(true)
    try {
      await api.config.reload()
      setRequiresReload(false)
      toast.success(t('settings.reloadTitle'), {
        description: t('settings.reloadDesc'),
      })
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('settings.reloadFailed')
      toast.error(t('settings.reloadFailed'), { description: msg })
    } finally {
      setIsReloading(false)
    }
  }

  const handleReset = () => {
    if (baseline) {
      setSettings(baseline)
    } else {
      setSettings(initialSettings)
    }
    setChangedFields(new Set())
    setValidationErrors([])
    toast.info(t('settings.resetTitle'), {
      description: t('settings.resetDesc'),
    })
  }

  const resetSection = (keys: (keyof typeof initialSettings)[]) => {
    const source = baseline || initialSettings
    const newSettings: FormSettings = { ...settings }
    const patch = newSettings as Record<keyof FormSettings, unknown>
    keys.forEach((key) => {
      patch[key] = source[key]
    })
    setSettings(newSettings)

    setChangedFields((prev) => {
      const newSet = new Set(prev)
      keys.forEach((key) => newSet.delete(key))
      return newSet
    })

    toast.info(t('settings.sectionResetTitle'), {
      description: t('settings.sectionResetDesc'),
    })
  }

  return (
    <AppShell title={t('nav.settings')} subtitle={t('settings.subtitle')}>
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
                {t('settings.unsavedChanges', { count: changedFields.size })}
              </span>
            ) : (
              <p className="text-sm text-muted-foreground">
                {t('settings.configureBelow')}
              </p>
            )}
          </div>
          <div className="flex items-center gap-3">
            {saveSuccess && (
              <span className="flex items-center gap-1.5 text-sm text-status-healthy animate-fade-in">
                <CheckCircle className="h-4 w-4" />
                {t('settings.savedTitle')}
              </span>
            )}
            {requiresReload && (
              <span className="flex items-center gap-1.5 rounded-full bg-status-pending/10 px-2.5 py-1 text-xs font-medium text-status-pending">
                <AlertTriangle className="h-3 w-3" />
                {t('settings.reloadRequired')}
              </span>
            )}
            {validationErrors.length > 0 && (
              <span className="flex items-center gap-1.5 text-sm text-destructive">
                <AlertCircle className="h-4 w-4" />
                {t('settings.errorCount', { count: validationErrors.length })}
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
              {isReloading ? t('settings.reloading') : t('common.refresh')}
            </Button>
            <Button variant="outline" onClick={handleReset} className="gap-2" disabled={isSaving}>
              <RotateCcw className="h-4 w-4" />
              {t('settings.resetAll')}
            </Button>
            <Button onClick={handleSave} disabled={isSaving || !hasChanges} className="gap-2">
              {isSaving ? (
                <>
                  <Loader2 className="h-4 w-4 animate-spin" />
                  {t('settings.saving')}
                </>
              ) : (
                <>
                  <Save className="h-4 w-4" />
                  {t('settings.saveChanges')}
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
                <p className="text-sm font-medium text-destructive">{t('settings.fixErrorsTitle')}</p>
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

        {/* Run Mode */}
        <SettingsSection
          icon={Send}
          title={t('settings.secModeTitle')}
          description={t('settings.secModeDesc')}
          onReset={() => resetSection(['mode'])}
        >
          <SettingRow
            label={t('settings.mode')}
            description={
              settings.mode === 'distributor'
                ? t('settings.modeDistributorDesc')
                : t('settings.modeProxyDesc')
            }
          >
            <Select value={settings.mode} onValueChange={(v) => updateSetting('mode', v)}>
              <SelectTrigger className={cn("w-[200px]", changedFields.has('mode') && "border-primary")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="proxy">{t('settings.modeProxy')}</SelectItem>
                <SelectItem value="distributor">{t('settings.modeDistributor')}</SelectItem>
              </SelectContent>
            </Select>
          </SettingRow>
          {/* Mode description cards */}
          <div className="grid grid-cols-1 gap-3 pt-2 sm:grid-cols-2">
            <div
              className={cn(
                "rounded-xl border p-4 transition-colors",
                settings.mode === 'proxy'
                  ? "border-primary/40 bg-primary/5"
                  : "border-border"
              )}
            >
              <div className="flex items-center gap-2">
                <Network className="h-4 w-4 text-muted-foreground" />
                <span className="text-sm font-medium text-foreground">{t('settings.modeProxy')}</span>
              </div>
              <p className="mt-1.5 text-xs text-muted-foreground">{t('settings.modeProxyDesc')}</p>
            </div>
            <div
              className={cn(
                "rounded-xl border p-4 transition-colors",
                settings.mode === 'distributor'
                  ? "border-primary/40 bg-primary/5"
                  : "border-border"
              )}
            >
              <div className="flex items-center gap-2">
                <Send className="h-4 w-4 text-muted-foreground" />
                <span className="text-sm font-medium text-foreground">{t('settings.modeDistributor')}</span>
              </div>
              <p className="mt-1.5 text-xs text-muted-foreground">{t('settings.modeDistributorDesc')}</p>
            </div>
          </div>
        </SettingsSection>

        {/* General */}
        <SettingsSection
          icon={Settings}
          title={t('settings.secGeneralTitle')}
          description={t('settings.secGeneralDesc')}
          onReset={() => resetSection(['systemName', 'logLevel', 'enableMetrics'])}
        >
          <SettingRow label={t('settings.systemName')} description={t('settings.systemNameDesc')}>
            <Input
              value={settings.systemName}
              onChange={(e) => updateSetting('systemName', e.target.value)}
              className={cn("w-[200px]", changedFields.has('systemName') && "border-primary")}
            />
          </SettingRow>
          <SettingRow
            label={t('settings.logLevel')}
            description={t('settings.logLevelDesc')}
            recommended="info"
          >
            <Select value={settings.logLevel} onValueChange={(v) => updateSetting('logLevel', v)}>
              <SelectTrigger className={cn("w-[140px]", changedFields.has('logLevel') && "border-primary")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="debug">{t('settings.logDebug')}</SelectItem>
                <SelectItem value="info">{t('settings.logInfo')}</SelectItem>
                <SelectItem value="warn">{t('settings.logWarn')}</SelectItem>
                <SelectItem value="error">{t('settings.logError')}</SelectItem>
              </SelectContent>
            </Select>
          </SettingRow>
          <SettingRow label={t('settings.enableMetrics')} description={t('settings.enableMetricsDesc')}>
            <Switch
              checked={settings.enableMetrics}
              onCheckedChange={(v) => updateSetting('enableMetrics', v)}
            />
          </SettingRow>
        </SettingsSection>

        {/* Entry / Listener */}
        <SettingsSection
          icon={Server}
          title={t('settings.secEntryTitle')}
          description={t('settings.secEntryDesc')}
          needsReload
          onReset={() => resetSection(['httpPort', 'socksPort', 'bindAddress', 'allowLan'])}
        >
          <SettingRow
            label={t('settings.httpPort')}
            description={t('settings.httpPortDesc')}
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
            label={t('settings.socksPort')}
            description={t('settings.socksPortDesc')}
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
          <SettingRow label={t('settings.bindAddress')} description={t('settings.bindAddressDesc')}>
            <Input
              value={settings.bindAddress}
              onChange={(e) => updateSetting('bindAddress', e.target.value)}
              className={cn("w-[160px] font-mono", changedFields.has('bindAddress') && "border-primary")}
            />
          </SettingRow>
          <SettingRow label={t('settings.allowLan')} description={t('settings.allowLanDesc')}>
            <Switch
              checked={settings.allowLan}
              onCheckedChange={(v) => updateSetting('allowLan', v)}
            />
          </SettingRow>
        </SettingsSection>

        {/* Multi-port Mode */}
        <SettingsSection
          icon={Network}
          title={t('settings.secMultiPortTitle')}
          description={t('settings.secMultiPortDesc')}
          needsReload
          onReset={() => resetSection(['enableMultiPort', 'portRangeStart', 'portRangeEnd'])}
        >
          <SettingRow
            label={t('settings.enableMultiPort')}
            description={t('settings.enableMultiPortDesc')}
          >
            <Switch
              checked={settings.enableMultiPort}
              onCheckedChange={(v) => updateSetting('enableMultiPort', v)}
            />
          </SettingRow>
          {settings.enableMultiPort && (
            <>
              <SettingRow
                label={t('settings.portRangeStart')}
                description={t('settings.portRangeStartDesc')}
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
                label={t('settings.portRangeEnd')}
                description={t('settings.portRangeEndDesc')}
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
          title={t('settings.secStrategyTitle')}
          description={t('settings.secStrategyDesc')}
          onReset={() => resetSection(['strategy', 'maxRetries', 'retryDelay'])}
        >
          <SettingRow
            label={t('settings.strategy')}
            description={t('settings.strategyDesc')}
            recommended="round-robin"
          >
            <Select value={settings.strategy} onValueChange={(v) => updateSetting('strategy', v)}>
              <SelectTrigger className={cn("w-[180px]", changedFields.has('strategy') && "border-primary")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="round-robin">{t('settings.strategyRoundRobin')}</SelectItem>
                <SelectItem value="random">{t('settings.strategyRandom')}</SelectItem>
                <SelectItem value="least-latency">{t('settings.strategyLeastLatency')}</SelectItem>
                <SelectItem value="least-connections">{t('settings.strategyLeastConnections')}</SelectItem>
                <SelectItem value="weighted">{t('settings.strategyWeighted')}</SelectItem>
              </SelectContent>
            </Select>
          </SettingRow>
          <SettingRow label={t('settings.maxRetries')} description={t('settings.maxRetriesDesc')}>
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
          <SettingRow label={t('settings.retryDelay')} description={t('settings.retryDelayDesc')}>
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
          title={t('settings.secHealthTitle')}
          description={t('settings.secHealthDesc')}
          onReset={() => resetSection(['healthCheckInterval', 'healthCheckTimeout', 'unhealthyThreshold', 'autoBlacklist'])}
        >
          <SettingRow
            label={t('settings.checkInterval')}
            description={t('settings.checkIntervalDesc')}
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
              <span className="text-sm text-muted-foreground">{t('settings.seconds')}</span>
            </div>
          </SettingRow>
          <SettingRow
            label={t('settings.timeout')}
            description={t('settings.timeoutDesc')}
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
              <span className="text-sm text-muted-foreground">{t('settings.seconds')}</span>
            </div>
          </SettingRow>
          <SettingRow
            label={t('settings.unhealthyThreshold')}
            description={t('settings.unhealthyThresholdDesc')}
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
            label={t('settings.autoBlacklist')}
            description={t('settings.autoBlacklistDesc')}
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
          title={t('settings.secRefreshTitle')}
          description={t('settings.secRefreshDesc')}
          onReset={() => resetSection(['autoRefresh', 'refreshInterval', 'refreshOnStartup'])}
        >
          <SettingRow label={t('settings.autoRefresh')} description={t('settings.autoRefreshDesc')}>
            <Switch
              checked={settings.autoRefresh}
              onCheckedChange={(v) => updateSetting('autoRefresh', v)}
            />
          </SettingRow>
          {settings.autoRefresh && (
            <SettingRow
              label={t('settings.refreshInterval')}
              description={t('settings.refreshIntervalDesc')}
              recommended="6"
            >
              <Select value={settings.refreshInterval} onValueChange={(v) => updateSetting('refreshInterval', v)}>
                <SelectTrigger className={cn("w-[140px]", changedFields.has('refreshInterval') && "border-primary")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="1">{t('settings.everyNHours', { n: 1 })}</SelectItem>
                  <SelectItem value="3">{t('settings.everyNHours', { n: 3 })}</SelectItem>
                  <SelectItem value="6">{t('settings.everyNHours', { n: 6 })}</SelectItem>
                  <SelectItem value="12">{t('settings.everyNHours', { n: 12 })}</SelectItem>
                  <SelectItem value="24">{t('settings.everyNHours', { n: 24 })}</SelectItem>
                </SelectContent>
              </Select>
            </SettingRow>
          )}
          <SettingRow
            label={t('settings.refreshOnStartup')}
            description={t('settings.refreshOnStartupDesc')}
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
          title={t('settings.secGeoipTitle')}
          description={t('settings.secGeoipDesc')}
          onReset={() => resetSection(['enableGeoIP', 'geoIPDatabase', 'preferredRegions'])}
        >
          <SettingRow
            label={t('settings.enableGeoip')}
            description={t('settings.enableGeoipDesc')}
          >
            <Switch
              checked={settings.enableGeoIP}
              onCheckedChange={(v) => updateSetting('enableGeoIP', v)}
            />
          </SettingRow>
          {settings.enableGeoIP && (
            <>
              <SettingRow label={t('settings.geoipDatabase')} description={t('settings.geoipDatabaseDesc')}>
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
                label={t('settings.preferredRegions')}
                description={t('settings.preferredRegionsDesc')}
              >
                <Select value={settings.preferredRegions} onValueChange={(v) => updateSetting('preferredRegions', v)}>
                  <SelectTrigger className={cn("w-[180px]", changedFields.has('preferredRegions') && "border-primary")}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="Asia Pacific">{t('settings.regionAsiaPacific')}</SelectItem>
                    <SelectItem value="Europe">{t('settings.regionEurope')}</SelectItem>
                    <SelectItem value="North America">{t('settings.regionNorthAmerica')}</SelectItem>
                    <SelectItem value="Any">{t('settings.regionAny')}</SelectItem>
                  </SelectContent>
                </Select>
              </SettingRow>
            </>
          )}
        </SettingsSection>

        {/* API Keys — more prominent in distributor mode */}
        <div className={cn(
          "rounded-2xl border bg-card transition-colors",
          isDistributor ? "border-primary/40 ring-1 ring-primary/20" : "border-border"
        )}>
          <div className="flex items-start justify-between border-b border-border p-5">
            <div className="flex items-start gap-4">
              <div className={cn(
                "flex h-10 w-10 items-center justify-center rounded-lg",
                isDistributor ? "bg-primary/10" : "bg-muted"
              )}>
                <Key className={cn("h-5 w-5", isDistributor ? "text-primary" : "text-muted-foreground")} />
              </div>
              <div>
                <div className="flex items-center gap-2">
                  <h3 className="text-sm font-semibold text-foreground">{t('settings.secApiKeysTitle')}</h3>
                  {isDistributor && (
                    <span className="rounded-full bg-primary/10 px-2 py-0.5 text-[10px] font-medium text-primary">
                      {t('settings.modeDistributor')}
                    </span>
                  )}
                </div>
                <p className="mt-0.5 text-xs text-muted-foreground">{t('settings.secApiKeysDesc')}</p>
              </div>
            </div>
          </div>
          <div className="p-5">
            <p className="mb-4 flex items-center gap-1.5 text-xs text-muted-foreground">
              <Info className="h-3 w-3" />
              {t('settings.apiKeysHint')}
            </p>

            {/* Add new key form */}
            <div className="flex items-end gap-2 border-b border-border pb-4">
              <div className="flex-1 space-y-1">
                <label className="text-xs font-medium text-foreground">{t('settings.apiKeyName')}</label>
                <Input
                  value={newKeyName}
                  onChange={(e) => setNewKeyName(e.target.value)}
                  placeholder={t('settings.apiKeyNamePlaceholder')}
                  className="h-9"
                />
              </div>
              <div className="flex-1 space-y-1">
                <label className="text-xs font-medium text-foreground">{t('settings.apiKeyKey')}</label>
                <Input
                  value={newKeyKey}
                  onChange={(e) => setNewKeyKey(e.target.value)}
                  placeholder={t('settings.apiKeyKeyPlaceholder')}
                  className="h-9 font-mono"
                />
              </div>
              <Button
                onClick={handleAddKey}
                disabled={addingKey || !newKeyName.trim() || !newKeyKey.trim()}
                size="sm"
                className="gap-2"
              >
                {addingKey ? (
                  <Loader2 className="h-4 w-4 animate-spin" />
                ) : (
                  <Plus className="h-4 w-4" />
                )}
                {t('settings.addApiKey')}
              </Button>
            </div>

            {/* Existing keys list */}
            {apiKeysLoading ? (
              <div className="flex items-center justify-center py-8">
                <Loader2 className="h-5 w-5 animate-spin text-muted-foreground" />
              </div>
            ) : apiKeys.length === 0 ? (
              <div className="py-8 text-center">
                <p className="text-sm font-medium text-muted-foreground">{t('settings.apiKeyEmpty')}</p>
                <p className="mt-1 text-xs text-muted-foreground">{t('settings.apiKeyEmptyDesc')}</p>
              </div>
            ) : (
              <div className="divide-y divide-border">
                {apiKeys.map((k) => (
                  <div key={k.name} className="flex items-center gap-3 py-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-muted shrink-0">
                      <Key className="h-4 w-4 text-muted-foreground" />
                    </div>
                    <div className="flex-1 min-w-0">
                      <p className="text-sm font-medium text-foreground truncate">{k.name}</p>
                      <p className="text-xs text-muted-foreground font-mono truncate">
                        {revealedKeys.has(k.name) ? k.key : '•'.repeat(Math.min(k.key.length, 24)) || t('settings.apiKeyMasked')}
                      </p>
                    </div>
                    <Button
                      variant="ghost"
                      size="icon"
                      className="h-8 w-8 shrink-0"
                      onClick={() => toggleKeyReveal(k.name)}
                    >
                      {revealedKeys.has(k.name) ? (
                        <EyeOff className="h-4 w-4" />
                      ) : (
                        <Eye className="h-4 w-4" />
                      )}
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      className="h-8 w-8 shrink-0 text-destructive hover:text-destructive"
                      onClick={() => {
                        setDeleteKeyName(k.name)
                        setShowApiKeyDeleteDialog(true)
                      }}
                    >
                      <Trash2 className="h-4 w-4" />
                    </Button>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>

        {/* Config Import/Export (G3) */}
        <SettingsSection
          icon={FileWarning}
          title={t('settings.secConfigIoTitle')}
          description={t('settings.secConfigIoDesc')}
        >
          <SettingRow
            label={t('settings.configExport')}
            description={t('settings.configExportDesc')}
          >
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                className="h-9 gap-2"
                onClick={() => handleExportConfig(false)}
                disabled={exporting}
              >
                {exporting ? <Loader2 className="h-4 w-4 animate-spin" /> : <Download className="h-4 w-4" />}
                {t('settings.configExportRedacted')}
              </Button>
              <Button
                variant="outline"
                size="sm"
                className="h-9 gap-2"
                onClick={() => setShowExportSecretsDialog(true)}
                disabled={exporting}
              >
                {t('settings.configExportSecrets')}
              </Button>
            </div>
          </SettingRow>
          <SettingRow
            label={t('settings.configImport')}
            description={t('settings.configImportDesc')}
          >
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                className="h-9 gap-2"
                onClick={handlePickImport}
                disabled={importing}
              >
                {importing ? <Loader2 className="h-4 w-4 animate-spin" /> : <Upload className="h-4 w-4" />}
                {t('settings.configImportPick')}
              </Button>
              <input
                ref={fileInputRef}
                type="file"
                accept=".yaml,.yml,text/yaml,application/yaml"
                className="hidden"
                onChange={handleImportFileChosen}
              />
            </div>
          </SettingRow>
        </SettingsSection>

        {/* Backup / Restore (G4) */}
        <SettingsSection
          icon={Database}
          title={t('settings.secBackupTitle')}
          description={t('settings.secBackupDesc')}
        >
          <SettingRow
            label={t('settings.backup')}
            description={t('settings.backupDesc')}
          >
            <Button
              variant="outline"
              size="sm"
              className="h-9 gap-2"
              onClick={handleBackup}
              disabled={backing}
            >
              {backing ? <Loader2 className="h-4 w-4 animate-spin" /> : <Download className="h-4 w-4" />}
              {t('settings.backup')}
            </Button>
          </SettingRow>
          <SettingRow
            label={t('settings.restore')}
            description={t('settings.restoreDesc')}
          >
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                className="h-9 gap-2"
                onClick={handlePickRestore}
                disabled={restoring}
              >
                {restoring ? <Loader2 className="h-4 w-4 animate-spin" /> : <Upload className="h-4 w-4" />}
                {t('settings.restorePick')}
              </Button>
              <input
                ref={restoreInputRef}
                type="file"
                accept=".db,application/octet-stream"
                className="hidden"
                onChange={handleRestoreFileChosen}
              />
            </div>
          </SettingRow>
        </SettingsSection>
      </div>

      {/* Import confirm dialog */}
      <AlertDialog open={showImportDialog} onOpenChange={setShowImportDialog}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('settings.configImportDialogTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {t('settings.configImportDialogDesc', { name: pendingImportName })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel
              onClick={() => {
                setPendingImport(null)
                setPendingImportName('')
              }}
              disabled={importing}
            >
              {t('common.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault()
                handleConfirmImport()
              }}
              disabled={importing}
            >
              {importing ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
              {t('settings.configImportConfirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Restore confirm dialog */}
      <AlertDialog open={showRestoreDialog} onOpenChange={setShowRestoreDialog}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('settings.restoreDialogTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {t('settings.restoreDialogDesc', { name: pendingRestore?.name ?? '' })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel
              onClick={() => {
                setPendingRestore(null)
              }}
              disabled={restoring}
            >
              {t('common.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault()
                handleConfirmRestore()
              }}
              disabled={restoring}
            >
              {restoring ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
              {t('settings.restoreConfirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* API key delete confirm dialog */}
      <AlertDialog open={showApiKeyDeleteDialog} onOpenChange={setShowApiKeyDeleteDialog}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('settings.apiKeyDeleteDialogTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {t('settings.apiKeyDeleteDialogDesc')}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel
              onClick={() => {
                setDeleteKeyName(null)
              }}
            >
              {t('common.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-white hover:bg-destructive/90"
              onClick={(e) => {
                e.preventDefault()
                if (deleteKeyName) {
                  handleDeleteKey(deleteKeyName)
                }
                setDeleteKeyName(null)
                setShowApiKeyDeleteDialog(false)
              }}
            >
              {t('common.delete')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Export-with-secrets confirm dialog */}
      <AlertDialog open={showExportSecretsDialog} onOpenChange={setShowExportSecretsDialog}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('settings.configExportSecretsDialogTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {t('settings.configExportSecretsDialogDesc')}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('common.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault()
                setShowExportSecretsDialog(false)
                handleExportConfig(true)
              }}
              disabled={exporting}
            >
              {exporting ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
              {t('settings.configExportSecrets')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Unsaved changes dialog.
          NOTE: the in-app navigation-block path that would drive this dialog
          (setPendingNavigation) was never wired, so showUnsavedDialog is never
          set true. The beforeunload listener above still guards a real tab
          close / external nav with unsaved changes. The AlertDialog markup is
          kept as a placeholder for a future route-interception guard; if that
          is not planned, this block and the showUnsavedDialog/pendingNavigation
          state can be removed. */}
      <AlertDialog open={showUnsavedDialog} onOpenChange={setShowUnsavedDialog}>
        <AlertDialogContent className="hidden">
          <AlertDialogHeader>
            <AlertDialogTitle>{t('settings.unsavedDialogTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {t('settings.unsavedDialogDesc')}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel onClick={() => setPendingNavigation(null)}>
              {t('settings.stay')}
            </AlertDialogCancel>
            <AlertDialogAction onClick={() => {
              if (pendingNavigation) {
                window.location.href = pendingNavigation
              }
            }}>
              {t('settings.leave')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </AppShell>
  )
}
