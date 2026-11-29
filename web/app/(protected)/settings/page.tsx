'use client'

import { useState, useEffect, useCallback, useRef, useId, cloneElement, isValidElement, Children } from 'react'
import { AppShell } from '@/components/app-shell'
import { useFetch } from '@/hooks/use-fetch'
import { EntryKeysPanel } from '@/components/settings/entry-keys-panel'
import { ListenerProfiles } from '@/components/settings/listener-profiles'
import { RouteDryRun } from '@/components/route-dry-run'
import { EngineFields } from '@/components/settings/engine-fields'
import { AlertsEditor, alertDraftValid } from '@/components/settings/alerts-editor'
import { ScenarioEditor, scenarioDraftValid } from '@/components/scenario-editor'
import type { ScenarioTemplate, AlertSettings, EngineSettings } from '@/lib/types'
import type { ListenerProfile } from '@/lib/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { Textarea } from '@/components/ui/textarea'
import { ProbeTargetsEditor } from '@/components/probe-targets-editor'
import type { ProbeTarget } from '@/lib/types'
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
import { Settings as SettingsType, LogLevelSetting, Strategy, GeoIPDatabase } from '@/lib/types'
import { useI18n } from '@/lib/i18n'
import { useUnsavedChanges } from '@/lib/navigation-guard'
import { useAuth } from '@/lib/auth-context'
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
  Eye,
  EyeOff,
  Send,
  Download,
  Upload,
  FileWarning,
  Database,
  Link2,
  Wand2,
} from 'lucide-react'

interface SettingsSectionProps {
  id?: string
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
  id,
  icon: Icon,
  title,
  description,
  children,
  needsReload,
  onReset,
}: SettingsSectionProps) {
  const { t } = useI18n()
  return (
    <section id={id} className="scroll-mt-44 rounded-2xl border border-border bg-card">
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
        <div className="flex flex-wrap items-center gap-2">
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
    </section>
  )
}

interface SettingRowProps {
  label: string
  description?: string
  recommended?: string
  error?: string
  children: React.ReactNode
}

// Controls that render a natively labelable element, so a <label htmlFor>
// names them. Radix Slider is not one of these: it renders role="slider" on its
// Thumb, so it is named via aria-labelledby on the Slider (forwarded to the
// thumbs by components/ui/slider.tsx). Without this the controls had no
// accessible name (WCAG 1.3.1 / 3.3.2 / 4.1.2 — see
// docs/DEEP_REVIEW_2026-09-08.md R35).
const LABELABLE_CONTROLS = new Set<unknown>([Input, Textarea, Switch, SelectTrigger, ChoiceSelect])

// assignControlA11y walks the (possibly nested) control tree and stamps the
// labelling/description attributes onto the actual control, recursing through
// wrapper elements (e.g. an input inside a flex row).
function assignControlA11y(
  node: React.ReactNode,
  id: string,
  labelId: string,
  describedBy: string | undefined,
  invalid: boolean,
): React.ReactNode {
  if (!isValidElement(node)) return node
  const el = node as React.ReactElement<Record<string, unknown>>
  if (el.type === Slider) {
    return cloneElement(el, { 'aria-labelledby': labelId, 'aria-describedby': describedBy, 'aria-invalid': invalid || undefined })
  }
  if (LABELABLE_CONTROLS.has(el.type)) {
    return cloneElement(el, { id, 'aria-describedby': describedBy, 'aria-invalid': invalid || undefined })
  }
  const children = el.props.children as React.ReactNode
  if (children === undefined) return node
  return cloneElement(
    el,
    undefined,
    Children.map(children, (child) => assignControlA11y(child, id, labelId, describedBy, invalid)),
  )
}

// containsSlider reports whether the control tree holds a Slider, whose field is
// named via aria-labelledby rather than label htmlFor.
function containsSlider(node: React.ReactNode): boolean {
  let found = false
  Children.forEach(node, (child) => {
    if (found || !isValidElement(child)) return
    const el = child as React.ReactElement<Record<string, unknown>>
    if (el.type === Slider) {
      found = true
      return
    }
    found = containsSlider(el.props.children as React.ReactNode)
  })
  return found
}

export function SettingRow({ label, description, recommended, error, children }: SettingRowProps) {
  const { t } = useI18n()
  // useId returns colons ("<r1>") which are awkward in ids/CSS selectors; strip.
  const controlId = `setting-${useId().replace(/:/g, '')}`
  const labelId = `${controlId}-label`
  const descId = `${controlId}-desc`
  const recId = `${controlId}-rec`
  const errId = `${controlId}-err`
  const describedBy =
    [description && descId, recommended && recId, error && errId].filter(Boolean).join(' ') || undefined
  // A Slider field is named through aria-labelledby on its thumb, so the
  // <label> must not claim a htmlFor association it cannot honour.
  const labelFor = containsSlider(children) ? undefined : controlId
  return (
    <div className="flex flex-col items-start justify-between gap-3 border-b border-border py-4 last:border-0 lg:flex-row lg:gap-8">
      <div className="space-y-1">
        <label id={labelId} htmlFor={labelFor} className="text-sm font-medium text-foreground">{label}</label>
        {description && (
          <p id={descId} className="text-xs text-muted-foreground">
            {description}
          </p>
        )}
        {recommended && (
          <p id={recId} className="flex items-center gap-1 text-xs text-primary">
            <Info className="h-3 w-3" />
            {t('settings.recommended', { value: recommended })}
          </p>
        )}
        {error && (
          <p id={errId} className="flex items-center gap-1 text-xs text-destructive">
            <AlertCircle className="h-3 w-3" />
            {error}
          </p>
        )}
      </div>
      <div className="w-full min-w-0 lg:w-auto lg:shrink-0">{assignControlA11y(children, controlId, labelId, describedBy, Boolean(error))}</div>
    </div>
  )
}

// Initial settings values
const initialSettings = {
  subscriptionTitle: '',
  subscriptionInterval: '1',
  engine: undefined as EngineSettings | undefined,
  alerts: undefined as AlertSettings | undefined,
  scenarios: [] as ScenarioTemplate[],
	checkTargets: [] as ProbeTarget[],
	allowInsecureProxyTLS: false,
	proxyAllowedCIDRs: '',
	proxyDNS: '',
	fetchAllowedCIDRs: '',
  fetchProxyMode: 'auto',
  fetchProxyURL: '',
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
  connectTimeoutSeconds: '30',
  hedgeDelayMilliseconds: '0',
  healthCheckInterval: '60',
  healthCheckTimeout: '10',
  unhealthyThreshold: [3],
  autoBlacklist: true,
  cleanupEnabled: true,
  cleanupFailures: '3',
  cleanupAfter: '1800',
  cleanupCooldown: '86400',
  cleanupOfflineGrace: '0',
  autoRefresh: true,
  refreshInterval: '6',
  refreshOnStartup: true,
  enableGeoIP: true,
  geoIPDatabase: 'maxmind',
  preferredRegions: 'Any',
  subToken: '',
}

// Map the backend Settings JSON (numbers) to the form's mixed string/array shape.
type FormSettings = typeof initialSettings
function mapConfigToForm(cfg: Partial<SettingsType>): FormSettings {
  const num = (v: unknown, fallback: number) =>
    typeof v === 'number' && Number.isFinite(v) ? v : fallback
  return {
	checkTargets: cfg.checkTargets ?? [],
    subscriptionTitle: cfg.subscription?.title ?? '',
    subscriptionInterval: String(cfg.subscription?.updateIntervalHours ?? 1),
    engine: cfg.engine,
    alerts: cfg.alerts ? { ...cfg.alerts, rules: cfg.alerts.rules ?? [] } : undefined,
    scenarios: cfg.scenarios ?? [],
	allowInsecureProxyTLS: cfg.outbound?.allowInsecureProxyTLS ?? false,
	proxyAllowedCIDRs: cfg.outbound?.proxyAllowedCIDRs?.join('\n') ?? '',
	proxyDNS: cfg.outbound?.proxyDNS ?? '',
	fetchAllowedCIDRs: cfg.outbound?.fetchAllowedCIDRs?.join('\n') ?? '',
    fetchProxyMode: !cfg.outbound?.fetchProxy || cfg.outbound.fetchProxy === 'auto' ? 'auto' : cfg.outbound.fetchProxy === 'direct' ? 'direct' : 'custom',
    fetchProxyURL: cfg.outbound?.fetchProxy && !['auto', 'direct'].includes(cfg.outbound.fetchProxy) ? cfg.outbound.fetchProxy : '',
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
    connectTimeoutSeconds: String(num(cfg.connectTimeoutSeconds, 30)),
    hedgeDelayMilliseconds: String(num(cfg.hedgeDelayMilliseconds, 0)),
    healthCheckInterval: String(num(cfg.healthCheckInterval, 60)),
    healthCheckTimeout: String(num(cfg.healthCheckTimeout, 10)),
    unhealthyThreshold: [num(cfg.unhealthyThreshold, 3)],
    autoBlacklist: cfg.autoBlacklist ?? initialSettings.autoBlacklist,
    cleanupEnabled: cfg.cleanup?.enabled ?? true,
    cleanupFailures: String(cfg.cleanup?.failures ?? 3),
    cleanupAfter: String(cfg.cleanup?.afterSeconds ?? 1800),
    cleanupCooldown: String(cfg.cleanup?.cooldownSeconds ?? 86400),
    cleanupOfflineGrace: String(cfg.cleanup?.offlineGraceSeconds ?? 0),
    autoRefresh: cfg.autoRefresh ?? initialSettings.autoRefresh,
    refreshInterval: String(num(cfg.refreshInterval, 6)),
    refreshOnStartup: cfg.refreshOnStartup ?? initialSettings.refreshOnStartup,
    enableGeoIP: cfg.enableGeoIP ?? initialSettings.enableGeoIP,
    geoIPDatabase: (cfg.geoIPDatabase as FormSettings['geoIPDatabase']) ?? initialSettings.geoIPDatabase,
    preferredRegions: cfg.preferredRegions || initialSettings.preferredRegions,
    subToken: cfg.subToken ?? initialSettings.subToken,
  }
}

// Map the form back to the contract Settings JSON (numbers where required).
function mapFormToConfig(s: FormSettings): SettingsType {
  return {
    subscription: { title: s.subscriptionTitle, updateIntervalHours: Number(s.subscriptionInterval) },
    engine: s.engine,
    alerts: s.alerts,
    scenarios: s.scenarios,
	checkTargets: s.checkTargets,
	outbound: { proxyDNS: s.proxyDNS.trim(), fetchProxy: s.fetchProxyMode === 'auto' ? '' : s.fetchProxyMode === 'direct' ? 'direct' : s.fetchProxyURL.trim(), allowInsecureProxyTLS: s.allowInsecureProxyTLS, proxyAllowedCIDRs: s.proxyAllowedCIDRs.split(/\s+/).filter(Boolean), fetchAllowedCIDRs: s.fetchAllowedCIDRs.split(/\s+/).filter(Boolean) },
    systemName: s.systemName,
    logLevel: s.logLevel as LogLevelSetting,
    enableMetrics: s.enableMetrics,
    mode: s.mode,
    httpPort: Number(s.httpPort) || 0,
    socksPort: Number(s.socksPort) || 0,
    bindAddress: s.bindAddress,
    allowLan: s.allowLan,
    enableMultiPort: s.enableMultiPort,
    portRangeStart: parseInt(s.portRangeStart) || 0,
    portRangeEnd: parseInt(s.portRangeEnd) || 0,
    strategy: s.strategy as Strategy,
    maxRetries: s.maxRetries[0] ?? 0,
    retryDelay: s.retryDelay[0] ?? 0,
    connectTimeoutSeconds: Number(s.connectTimeoutSeconds),
    hedgeDelayMilliseconds: Number(s.hedgeDelayMilliseconds),
    healthCheckInterval: Number(s.healthCheckInterval) || 0,
    healthCheckTimeout: Number(s.healthCheckTimeout) || 0,
    unhealthyThreshold: s.unhealthyThreshold[0] ?? 1,
    autoBlacklist: s.autoBlacklist,
    cleanup: { enabled: s.cleanupEnabled, failures: Number(s.cleanupFailures), afterSeconds: Number(s.cleanupAfter), cooldownSeconds: Number(s.cleanupCooldown), offlineGraceSeconds: Number(s.cleanupOfflineGrace) },
    autoRefresh: s.autoRefresh,
    refreshInterval: parseInt(s.refreshInterval) || 0,
    refreshOnStartup: s.refreshOnStartup,
    enableGeoIP: s.enableGeoIP,
    geoIPDatabase: s.geoIPDatabase as GeoIPDatabase,
    preferredRegions: s.preferredRegions,
    subToken: s.subToken,
  }
}

export default function SettingsPage() {
  const { t } = useI18n()
  const cleanupStatus = useFetch((signal) => api.nodes.cleanupStatus(signal), [], { pollMs: 15000 })
  const listenerStatus = useFetch(() => api.system.health(), [])
  const mixedPorts = listenerStatus.data?.listener?.mixed_ports
  const [isSaving, setIsSaving] = useState(false)
  const [isLoading, setIsLoading] = useState(true)
  const [saveSuccess, setSaveSuccess] = useState(false)
  const [validationErrors, setValidationErrors] = useState<ValidationError[]>([])
  const [requiresReload, setRequiresReload] = useState(false)
  const [isReloading, setIsReloading] = useState(false)

  const [keysRevision, setKeysRevision] = useState(0)
	const [listenerProfiles, setListenerProfiles] = useState<ListenerProfile[]>([])
	const [profilesDirty, setProfilesDirty] = useState(false)
	const [profilesBusy, setProfilesBusy] = useState(false)
	const [profilesRevision, setProfilesRevision] = useState(0)

  // Subscription token visibility (settings page). The token is a shared
  // credential for the public /api/sub feed; the field is masked by default.
  const [showSubToken, setShowSubToken] = useState(false)

  // Config import/export (G3). exporting downloads the full config YAML
  // (secrets redacted by default); importing replaces the live config from a
  // chosen YAML file. Both are admin-only on the backend.
  const [exporting, setExporting] = useState(false)
  const [importing, setImporting] = useState(false)
  const importBusy = useRef(false)
  const [showImportDialog, setShowImportDialog] = useState(false)
  const [pendingImport, setPendingImport] = useState<string | null>(null)
  const [pendingImportName, setPendingImportName] = useState<string>('')
  const fileInputRef = useRef<HTMLInputElement>(null)

  const [showExportSecretsDialog, setShowExportSecretsDialog] = useState(false)

  // Backup / restore (G4). backing up downloads a full store snapshot
  // (astroxy-<ts>.db) as raw bytes; restoring wipes + replaces the live store
  // from an uploaded snapshot and is always reload-required. Both are
  // admin-only on the backend.
  const [backing, setBacking] = useState(false)
  const [restoring, setRestoring] = useState(false)
  const restoreBusy = useRef(false)
  const [showRestoreDialog, setShowRestoreDialog] = useState(false)
  const [pendingRestore, setPendingRestore] = useState<File | null>(null)
  const restoreInputRef = useRef<HTMLInputElement>(null)

  // Settings state
  const [clientKeys,setClientKeys]=useState<SettingsType["entryAPIKeys"]>([])
  const [settings, setSettings] = useState(initialSettings)
  // The baseline loaded from the backend — used to compute "changed" fields.
  const [baseline, setBaseline] = useState<typeof initialSettings | null>(null)
  // Set when the GET /api/config load fails. While baseline is null this is
  // blocking: editing/saving is disabled so default values can never be PUT
  // back over the real config (see docs/DEEP_REVIEW_2026-09-08.md R33).
  const [loadError, setLoadError] = useState<string | null>(null)
  // Role gating (R36). Viewers get a read-only settings page; admin-only
  // operations (backup/restore, config import/export, key management) are
  // disabled for non-admins instead of being attempted and rejected by the API.
  const { isAdmin, role, refreshSession } = useAuth()
  const canEdit = isAdmin || role === 'operator'

  const mountedRef = useRef(true)
  const loadSeqRef = useRef(0)
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  const changedFields = new Set((Object.keys(settings) as (keyof FormSettings)[]).filter(
    (key) => JSON.stringify(settings[key]) !== JSON.stringify((baseline || initialSettings)[key]),
  ))
  const hasChanges = changedFields.size > 0
  useUnsavedChanges(hasChanges || profilesDirty)

  // Load through a stable ref for `t` so the initial fetch does not re-run when
  // the locale hydrates on mount (which would double-fetch the config).
  const tRef = useRef(t)
  tRef.current = t

  const loadSettings = useCallback(async () => {
    const seq = ++loadSeqRef.current
    setIsLoading(true)
    setLoadError(null)
    try {
      const cfg = await api.config.get()
      if (!mountedRef.current || seq !== loadSeqRef.current) return
      setClientKeys(cfg.entryAPIKeys || [])
      const mapped = mapConfigToForm(cfg)
      setSettings(mapped)
      setBaseline(mapped)
	  setListenerProfiles(cfg.listenerProfiles ?? [])
      setRequiresReload(!!cfg.requiresReload)
    } catch (err) {
      if (!mountedRef.current || seq !== loadSeqRef.current) return
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : tRef.current('settings.loadFailed')
      setLoadError(msg)
      toast.error(tRef.current('settings.loadFailed'), { description: msg })
    } finally {
      if (mountedRef.current && seq === loadSeqRef.current) setIsLoading(false)
    }
  }, [])

  // Load settings from the backend on mount.
  useEffect(() => {
    loadSettings()
  }, [loadSettings])

  // handleExportConfig downloads the live config as YAML. Secrets are
  // redacted on the server unless the operator opts in via the confirm
  // dialog (includeSecrets=true), which is the safer default for a file that
  // often gets shared or stashed in version control.
  const handleExportConfig = async (includeSecrets: boolean) => {
    if (!isAdmin) return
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
    if (!isAdmin || pendingImport == null || importBusy.current) return
    importBusy.current = true
    setImporting(true)
    try {
      const res = await api.config.import(pendingImport)
      toast.success(t('settings.configImportDone'), {
        description: res.reloadRequired
          ? t('settings.configImportReloadDesc')
          : t('settings.configImportAppliedDesc'),
      })
      setRequiresReload(!!res.reloadRequired)
      setKeysRevision(value => value + 1)
      await loadSettings()
      setShowImportDialog(false)
      setPendingImport(null)
      setPendingImportName('')
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('settings.configImportFailed')
      toast.error(t('settings.configImportFailed'), { description: msg })
    } finally {
      importBusy.current = false
      setImporting(false)
    }
  }

  // handleBackup downloads a full database snapshot via POST /api/backup. The
  // backend streams the store image with Content-Disposition: astroxy-<ts>.db;
  // we receive it as an ArrayBuffer and turn it into a Blob + browser download.
  const handleBackup = async () => {
    if (!isAdmin) return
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
    if (file.size > 256 * 1024 * 1024) {
      toast.error(t('settings.restoreTooLarge'))
      return
    }
    setPendingRestore(file)
    setShowRestoreDialog(true)
  }

  const handleConfirmRestore = async () => {
    if (!isAdmin || !pendingRestore || restoreBusy.current) return
    restoreBusy.current = true
    setRestoring(true)
    try {
      const res = await api.system.restore(pendingRestore)
      setRequiresReload(!!res.reloadRequired)
      toast.success(t('settings.restoreDone'), {
        description: res.reloadRequired
          ? t('settings.restoreReloadDesc')
          : undefined,
      })
      setShowRestoreDialog(false)
      setPendingRestore(null)
      await refreshSession()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('settings.restoreFailed')
      toast.error(t('settings.restoreFailed'), { description: msg })
    } finally {
      restoreBusy.current = false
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

    setValidationErrors((prev) => prev.filter((e) => e.field !== key))
  }, [])

  // generateSubToken fills the field with a fresh random token (32 hex chars)
  // so an operator can enable the subscription feed without inventing one. The
  // value is only persisted when the settings are saved.
  const generateSubToken = useCallback(() => {
    const bytes = new Uint8Array(16)
    if (typeof crypto !== 'undefined' && crypto.getRandomValues) {
      crypto.getRandomValues(bytes)
    } else {
      for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256)
    }
    const token = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
    updateSetting('subToken', token)
    setShowSubToken(true)
  }, [updateSetting])

  // Warn before leaving with unsaved changes

  const validateSettings = (): boolean => {
    const errors: ValidationError[] = []
    if (settings.proxyDNS.trim()) {
      try {
        const url = new URL(settings.proxyDNS.trim())
        if (url.protocol !== 'https:' || url.username || url.password || url.search || url.hash || url.pathname === '/' || !(/^\d+\.\d+\.\d+\.\d+$/.test(url.hostname) || url.hostname.startsWith('['))) throw new Error('invalid')
      } catch { errors.push({ field: 'proxyDNS', message: t('settings.proxyDNSInvalid') }) }
    }
    if (settings.fetchProxyMode === 'custom') {
      try {
        const url = new URL(settings.fetchProxyURL.trim())
        if (!['http:', 'https:', 'socks5:', 'socks5h:'].includes(url.protocol) || !url.hostname || url.username || url.password || url.search || url.hash || !['', '/'].includes(url.pathname) || (url.port && (Number(url.port) < 1 || Number(url.port) > 65535))) throw new Error()
      } catch { errors.push({ field: 'fetchProxyURL', message: t('downloadProxy.invalid') }) }
    }
    if (settings.engine?.enabled && (!(settings.engine.path || settings.engine.xrayPath) || ![settings.engine.maxProcesses, settings.engine.batchSize].every(Number.isInteger))) errors.push({ field: 'engine', message: t('engine.invalid') })
    if (!Number.isInteger(Number(settings.subscriptionInterval)) || Number(settings.subscriptionInterval) < 1 || Number(settings.subscriptionInterval) > 168 || [...settings.subscriptionTitle].length > 120 || /[\u0000-\u001f\u007f-\u009f]/u.test(settings.subscriptionTitle)) errors.push({ field: 'subscription', message: t('subscriptionMeta.invalid') })
    if (!alertDraftValid(settings.alerts)) errors.push({ field: 'alerts', message: t('alerts.invalid') })
    if (!scenarioDraftValid(settings.scenarios)) errors.push({ field: 'scenarios', message: t('scenarios.invalid') })
	const connectBudget = Number(settings.connectTimeoutSeconds), hedgeDelay = Number(settings.hedgeDelayMilliseconds)
	if (!Number.isInteger(connectBudget) || connectBudget < 1 || connectBudget > 300) errors.push({ field: 'connectTimeoutSeconds', message: t('connectionBudget.invalid') })
	if (!settings.hedgeDelayMilliseconds.trim() || !Number.isInteger(hedgeDelay) || (hedgeDelay !== 0 && (hedgeDelay < 10 || hedgeDelay > 5000))) errors.push({ field: 'hedgeDelayMilliseconds', message: t('connectionBudget.invalid') })
    
    // Port validation
    const httpPort = Number(settings.httpPort)
    if (!settings.httpPort.trim() || !Number.isInteger(httpPort) || httpPort < 0 || httpPort > 65535) {
      errors.push({ field: 'httpPort', message: t('settings.errPortRange') })
    }

    const socksPort = Number(settings.socksPort)
    if (!settings.socksPort.trim() || !Number.isInteger(socksPort) || socksPort < 0 || socksPort > 65535) {
      errors.push({ field: 'socksPort', message: t('settings.errPortRange') })
    }

    if (httpPort > 0 && httpPort === socksPort) {
      errors.push({ field: 'socksPort', message: t('settings.errPortSame') })
    }

    // Multi-port validation
    if (settings.enableMultiPort) {
      const start = Number(settings.portRangeStart)
      const end = Number(settings.portRangeEnd)

      if (!settings.portRangeStart.trim() || !Number.isInteger(start) || start < 1 || start > 65535) {
        errors.push({ field: 'portRangeStart', message: t('settings.errMultiPortRange') })
      }
      if (!settings.portRangeEnd.trim() || !Number.isInteger(end) || end < 1 || end > 65535) {
        errors.push({ field: 'portRangeEnd', message: t('settings.errMultiPortRange') })
      }
      if (start > end) {
        errors.push({ field: 'portRangeEnd', message: t('settings.errPortEndGreater') })
      }
      if ([httpPort, socksPort].some((port) => port > 0 && port >= start && port <= end)) {
        errors.push({ field: 'portRangeStart', message: t('settings.errPortRangeOverlap') })
      }
    }

    // Interval validation
    const healthInterval = Number(settings.healthCheckInterval)
    if (!Number.isSafeInteger(healthInterval) || healthInterval <= 0) {
      errors.push({ field: 'healthCheckInterval', message: t('settings.errIntervalRange') })
    }

    const timeout = Number(settings.healthCheckTimeout)
    if (!Number.isSafeInteger(timeout) || timeout <= 0) {
      errors.push({ field: 'healthCheckTimeout', message: t('settings.errTimeoutRange') })
    }

    for (const [field, min, max] of [['cleanupFailures', 2, 100], ['cleanupAfter', 60, 2592000], ['cleanupCooldown', 60, 2592000]] as const) {
      const value = Number(settings[field])
      if (!Number.isSafeInteger(value) || value < min || value > max) errors.push({ field, message: t('settings.cleanupRange', { min, max }) })
    }
    const offlineGrace = Number(settings.cleanupOfflineGrace)
    if (!Number.isSafeInteger(offlineGrace) || offlineGrace !== 0 && (offlineGrace < 3600 || offlineGrace > 2592000)) errors.push({ field: 'cleanupOfflineGrace', message: t('cleanupGrace.range') })
    setValidationErrors(errors)
    return errors.length === 0
  }

  const getFieldError = (field: string): string | undefined => {
    return validationErrors.find(e => e.field === field)?.message
  }

  const handleSave = async () => {
    // Refuse to save without a successfully loaded baseline (R33) or without
    // write permission (R36) — otherwise a full default payload could overwrite
    // the real config.
    if (!baseline || !canEdit) return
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
      const res = await api.config.reload()
      setRequiresReload(!!res.requiresReload)
      if (res.requiresReload) {
        toast.info(t('settings.reloadRequired'), { description: t('settings.reloadRequiredDesc') })
      } else {
        toast.success(t('settings.reloadTitle'), { description: t('settings.reloadDesc') })
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('settings.reloadFailed')
      toast.error(t('settings.reloadFailed'), { description: msg })
    } finally {
      setIsReloading(false)
    }
  }

  const handleReset = () => {
	setProfilesRevision(value => value + 1)
    if (baseline) {
      setSettings(baseline)
    } else {
      setSettings(initialSettings)
    }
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

    toast.info(t('settings.sectionResetTitle'), {
      description: t('settings.sectionResetDesc'),
    })
  }

  return (
    <AppShell title={t('nav.settings')} subtitle={t('settings.subtitle')}>
      <div className="space-y-6 animate-fade-in">
        {/* Save bar */}
        <div className={cn(
          "relative z-20 -mt-4 mb-6 flex flex-wrap items-center justify-between gap-3 sm:sticky sm:top-16 md:-mt-6 border-b bg-background/95 px-0 py-4 backdrop-blur-sm transition-colors",
          hasChanges ? "border-primary/30 bg-primary/5" : "border-border"
        )}>
          <div className="flex flex-wrap items-center gap-3">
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
          <div className="flex flex-wrap items-center gap-3">
            {saveSuccess && (
              <span className="flex items-center gap-1.5 text-sm text-status-healthy animate-fade-in">
                <CheckCircle className="h-4 w-4" />
                {t('settings.savedTitle')}
              </span>
            )}
            {profilesDirty && <a href="#settings-listeners" className="text-sm text-primary underline underline-offset-4">{t('listeners.unsaved')}</a>}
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
              disabled={isReloading || isSaving || !requiresReload || !canEdit || !baseline}
            >
              {isReloading ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <RefreshCw className="h-4 w-4" />
              )}
              {isReloading ? t('settings.reloading') : t('settings.reloadTitle')}
            </Button>
            <Button variant="outline" onClick={handleReset} className="gap-2" disabled={isSaving || profilesBusy || !canEdit || !baseline}>
              <RotateCcw className="h-4 w-4" />
              {t('settings.resetAll')}
            </Button>
            <Button onClick={handleSave} disabled={isSaving || !hasChanges || !baseline || !canEdit} className="gap-2">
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

        {requiresReload && (
          <p role="status" className="text-sm text-status-pending">
            {t('settings.reloadRequiredDesc')}
          </p>
        )}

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

        {/* No baseline yet: show a blocking error + retry on failure, and
            nothing while the first load is still in flight (R33). */}
        {!baseline ? (
          loadError && (
            <div className="rounded-2xl border border-destructive/30 bg-destructive/5 p-6 animate-fade-in">
              <div className="flex items-start gap-3">
                <AlertTriangle className="h-5 w-5 shrink-0 text-destructive" />
                <div className="space-y-2">
                  <p className="text-sm font-medium text-destructive">{t('settings.loadFailed')}</p>
                  <p className="text-xs text-muted-foreground">{loadError}</p>
                  <p className="text-xs text-muted-foreground">{t('settings.loadFailedBlockedDesc')}</p>
                  <Button variant="outline" size="sm" className="gap-2" onClick={loadSettings} disabled={isLoading}>
                    {isLoading ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
                    {t('common.retry')}
                  </Button>
                </div>
              </div>
            </div>
          )
        ) : (
          <>
            {/* Reload failed but we still have a previously loaded baseline:
                mark the data stale rather than blocking (R33). */}
            {loadError && baseline && (
              <div className="rounded-xl border border-status-pending/30 bg-status-pending/5 p-4 animate-fade-in">
                <div className="flex items-start gap-3">
                  <AlertTriangle className="h-4 w-4 shrink-0 text-status-pending" />
                  <div>
                    <p className="text-sm font-medium text-status-pending">{t('settings.staleConfigTitle')}</p>
                    <p className="text-xs text-muted-foreground">{loadError}</p>
                  </div>
                </div>
              </div>
            )}
            {/* Viewers/unknown roles are read-only; fieldset.disabled disables
                every nested control (R36). */}
            {!canEdit && (
              <div className="rounded-xl border border-status-pending/30 bg-status-pending/5 p-4 animate-fade-in">
                <div className="flex items-start gap-3">
                  <AlertTriangle className="h-4 w-4 shrink-0 text-status-pending" />
                  <p className="text-sm text-status-pending">{t('settings.readOnlyNotice')}</p>
                </div>
              </div>
            )}
            <nav aria-label={t('nav.settings')} className="flex flex-wrap gap-2">
              {['Mode', 'General', 'Subscription', 'Entry', 'MultiPort', 'Strategy', 'Health', 'Refresh', 'Geoip', 'ConfigIo', 'Backup'].map(section => <a key={section} href={`#settings-${section.toLowerCase()}`} className="rounded-lg border border-border bg-card px-3 py-2 text-sm text-muted-foreground transition-colors hover:border-primary/40 hover:text-primary">{t(`settings.sec${section}Title`)}</a>)}
              {isAdmin && [['listeners','listeners.title'],['dryrun','dryRun.title']].map(([id,label])=><a key={id} href={`#settings-${id}`} className="rounded-lg border border-border bg-card px-3 py-2 text-sm text-muted-foreground hover:text-primary">{t(label)}</a>)}
            </nav>
            <fieldset disabled={!canEdit} className="m-0 min-w-0 space-y-6 border-0 p-0">
        {/* Run Mode */}
        <SettingsSection
          icon={Send}
          id="settings-mode"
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
              <div className="flex flex-wrap items-center gap-2">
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
              <div className="flex flex-wrap items-center gap-2">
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
          id="settings-general"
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

        {/* Subscription token */}
        <SettingsSection
          icon={Link2}
          id="settings-subscription"
          title={t('settings.secSubscriptionTitle')}
          description={t('settings.secSubscriptionDesc')}
          onReset={isAdmin ? () => resetSection(['subToken']) : undefined}
        >
          {!isAdmin ? (
            <p className="text-sm text-muted-foreground">{t('settings.subTokenAdminOnly')}</p>
          ) : (
            <>
              {!settings.subToken && (
                <div className="mb-4 flex items-start gap-2 rounded-lg border border-status-pending/30 bg-status-pending/10 p-3 text-xs text-status-pending">
                  <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                  <span>{t('settings.subTokenNotConfigured')}</span>
                </div>
              )}
              <SettingRow
                label={t('settings.subToken')}
                description={t('settings.subTokenDesc')}
              >
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    type={showSubToken ? 'text' : 'password'}
                    value={settings.subToken}
                    onChange={(e) => updateSetting('subToken', e.target.value)}
                    placeholder={t('settings.subTokenPlaceholder')}
                    autoComplete="off"
                    className={cn('w-full font-mono sm:w-[240px]', changedFields.has('subToken') && 'border-primary')}
                  />
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="gap-2"
                    onClick={() => setShowSubToken((v) => !v)}
                  >
                    {showSubToken ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                    {showSubToken ? t('settings.hide') : t('settings.show')}
                  </Button>
                  <Button type="button" variant="outline" size="sm" className="gap-2" onClick={generateSubToken}>
                    <Wand2 className="h-4 w-4" />
                    {t('settings.generate')}
                  </Button>
                </div>
              </SettingRow>
            </>
          )}
        </SettingsSection>

        {/* Entry / Listener */}
        <SettingsSection
          icon={Server}
          id="settings-entry"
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
              min={0}
              max={65535}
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
              min={0}
              max={65535}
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
          id="settings-multiport"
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
          <div className="mb-4 flex flex-wrap items-center justify-between gap-3 rounded-lg bg-muted/50 p-3">
            <p className="text-sm text-muted-foreground">
              {listenerStatus.loading ? t('settings.listenerStatusLoading')
                : listenerStatus.error || !mixedPorts ? t('settings.listenerStatusUnavailable')
                : mixedPorts.length === 0 ? t('settings.noActiveMultiPorts')
                : `${t('settings.activeMultiPorts')}: ${mixedPorts[0]}${mixedPorts.length > 1 ? `–${mixedPorts[mixedPorts.length - 1]}` : ''}`}
            </p>
            <Button variant="ghost" size="sm" disabled={listenerStatus.loading} onClick={() => void listenerStatus.refresh()}>
              {t('settings.listenerStatusRetry')}
            </Button>
          </div>
          {settings.enableMultiPort && (
            <>
              <SettingRow
                label={t('settings.portRangeStart')}
                description={t('settings.portRangeStartDesc')}
                error={getFieldError('portRangeStart')}
              >
                <Input
                  type="number"
                  min={1}
                  max={65535}
                  step={1}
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
                  min={1}
                  max={65535}
                  step={1}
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

        {isAdmin && <ListenerProfiles key={profilesRevision} initialProfiles={listenerProfiles} health={listenerStatus} onDirtyChange={setProfilesDirty} onBusyChange={setProfilesBusy} onSaved={(profiles, reload) => { setListenerProfiles(profiles); setRequiresReload(reload) }} />}

        {isAdmin && <RouteDryRun settings={{entryAPIKeys:clientKeys,listenerProfiles}} />}
        {isAdmin && <SettingsSection icon={Network} title={t('subscriptionMeta.title')} description={t('subscriptionMeta.description')} onReset={() => resetSection(['subscriptionTitle', 'subscriptionInterval'])}>
          <SettingRow label={t('subscriptionMeta.name')} description={t('subscriptionMeta.nameHint')}>
            <Input value={settings.subscriptionTitle} maxLength={120} placeholder="Astroxy" onChange={e => updateSetting('subscriptionTitle', e.target.value)} />
          </SettingRow>
          <SettingRow label={t('subscriptionMeta.interval')} description={t('subscriptionMeta.intervalHint')}>
            <Input type="number" min={1} max={168} step={1} value={settings.subscriptionInterval} onChange={e => updateSetting('subscriptionInterval', e.target.value)} />
          </SettingRow>
        </SettingsSection>}

        {isAdmin && <SettingsSection icon={Network} title={t('engine.title')} description={t('engine.description')} onReset={() => resetSection(['engine'])}>
          <EngineFields value={settings.engine ?? { enabled: false, path: '', maxProcesses: 2, batchSize: 64 }} onChange={value => updateSetting('engine', value)} />
        </SettingsSection>}

        {isAdmin && <SettingsSection icon={Network} title={t('alerts.title')} description={t('alerts.description')} onReset={() => resetSection(['alerts'])}>
          <AlertsEditor value={settings.alerts ?? { enabled: false, url: '', rules: [] }} onChange={value => updateSetting('alerts', value)} />
        </SettingsSection>}

        <SettingsSection icon={Network} title={t('scenarios.title')} description={t('scenarios.description')} onReset={() => resetSection(['scenarios'])}>
          <ScenarioEditor value={settings.scenarios} onChange={value => updateSetting('scenarios', value)} />
        </SettingsSection>

        {/* Pool Strategy */}
        <SettingsSection
          icon={Layers}
          id="settings-strategy"
          title={t('settings.secStrategyTitle')}
          description={t('settings.secStrategyDesc')}
          onReset={() => resetSection(['strategy', 'preferredRegions', 'maxRetries', 'retryDelay', 'connectTimeoutSeconds', 'hedgeDelayMilliseconds'])}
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
          <SettingRow label={t('connectionBudget.timeout')} description={t('connectionBudget.timeoutHint')} error={getFieldError('connectTimeoutSeconds')}>
            <Input type="number" min={1} max={300} step={1} className="w-36" value={settings.connectTimeoutSeconds} onChange={e => updateSetting('connectTimeoutSeconds', e.target.value)} />
          </SettingRow>
          <SettingRow label={t('connectionBudget.hedge')} description={t('connectionBudget.hedgeHint')} error={getFieldError('hedgeDelayMilliseconds')}>
            <Input type="number" min={0} max={5000} step={1} className="w-36" value={settings.hedgeDelayMilliseconds} onChange={e => updateSetting('hedgeDelayMilliseconds', e.target.value)} />
          </SettingRow>
          <SettingRow
            label={t('settings.preferredRegions')}
            description={t('settings.preferredRegionsDesc')}
          >
            <Select value={settings.preferredRegions} onValueChange={(value) => updateSetting('preferredRegions', value)}>
              <SelectTrigger className={cn("w-[180px]", changedFields.has('preferredRegions') && "border-primary")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="Asia Pacific">{t('settings.regionAsiaPacific')}</SelectItem>
                <SelectItem value="Europe">{t('settings.regionEurope')}</SelectItem>
                <SelectItem value="North America">{t('settings.regionNorthAmerica')}</SelectItem>
                <SelectItem value="Oceania">{t('settings.regionOceania')}</SelectItem>
                <SelectItem value="Other">{t('settings.regionOther')}</SelectItem>
                <SelectItem value="Any">{t('settings.regionAny')}</SelectItem>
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
          id="settings-health"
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
            <div className="flex flex-wrap items-center gap-2">
              <Input
                type="number"
                value={settings.healthCheckInterval}
                min={1}
                step={1}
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
            <div className="flex flex-wrap items-center gap-2">
              <Input
                type="number"
                value={settings.healthCheckTimeout}
                min={1}
                step={1}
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

        <SettingsSection icon={Shield} title={t('checks.targetsTitle')} description={t('checks.globalHint')}>
          <ProbeTargetsEditor showTitle={false} value={settings.checkTargets} onChange={(value) => updateSetting('checkTargets', value)} />
        </SettingsSection>

        <SettingsSection icon={Shield} title={t('settings.outboundTitle')} description={t('settings.outboundDescription')}>
          <SettingRow label={t('downloadProxy.mode')} description={t('downloadProxy.hint')}>
            <ChoiceSelect value={settings.fetchProxyMode} onValueChange={value => updateSetting('fetchProxyMode', value)} disabled={!isAdmin} className="lg:w-80">
              <ChoiceOption value="auto">{t('downloadProxy.auto')}</ChoiceOption>
              <ChoiceOption value="direct">{t('downloadProxy.direct')}</ChoiceOption>
              <ChoiceOption value="custom">{t('downloadProxy.custom')}</ChoiceOption>
            </ChoiceSelect>
          </SettingRow>
          {settings.fetchProxyMode === 'custom' && <SettingRow label={t('downloadProxy.url')} description={t('downloadProxy.urlHint')} error={getFieldError('fetchProxyURL')}>
            <Input value={settings.fetchProxyURL} onChange={event => updateSetting('fetchProxyURL', event.target.value)} disabled={!isAdmin} placeholder="http://127.0.0.1:7890" className="w-full font-mono lg:w-80" />
          </SettingRow>}
          <SettingRow label={t('checks.insecureTLS')} description={t('checks.insecureTLSHint')}>
            <Switch checked={settings.allowInsecureProxyTLS} onCheckedChange={(value) => updateSetting('allowInsecureProxyTLS', value)} disabled={!isAdmin} />
          </SettingRow>
          <SettingRow label={t('settings.proxyDNS')} description={t('settings.proxyDNSDescription')} error={getFieldError('proxyDNS')}>
            <Input aria-label={t('settings.proxyDNS')} value={settings.proxyDNS} onChange={event => updateSetting('proxyDNS', event.target.value)} disabled={!isAdmin} placeholder="https://1.1.1.1/dns-query" className="w-full font-mono lg:w-80" />
          </SettingRow>
          <SettingRow label={t('settings.proxyAllowedCIDRs')} description={t('settings.proxyAllowedCIDRsDescription')}>
            <Textarea value={settings.proxyAllowedCIDRs} onChange={(e) => updateSetting('proxyAllowedCIDRs', e.target.value)} disabled={!isAdmin} rows={3} placeholder="10.20.0.0/16" className="w-full font-mono lg:w-80" />
          </SettingRow>
          <SettingRow label={t('settings.fetchAllowedCIDRs')} description={t('settings.fetchAllowedCIDRsDescription')}>
            <Textarea value={settings.fetchAllowedCIDRs} onChange={(e) => updateSetting('fetchAllowedCIDRs', e.target.value)} disabled={!isAdmin} rows={3} placeholder="192.168.1.10/32" className="w-full font-mono lg:w-80" />
          </SettingRow>
        </SettingsSection>

        <SettingsSection icon={Database} title={t('settings.cleanupTitle')} description={t('settings.cleanupDescription')}>
          <SettingRow label={t('cleanupGrace.label')} description={t('cleanupGrace.hint')} error={getFieldError('cleanupOfflineGrace')}>
            <Input type="number" min={0} max={2592000} step={1} required value={settings.cleanupOfflineGrace}
              onChange={e => updateSetting('cleanupOfflineGrace', e.target.value)} aria-invalid={!!getFieldError('cleanupOfflineGrace')} />
          </SettingRow>
          <SettingRow label={t('settings.cleanupEnabled')} description={t('settings.cleanupProtection')}>
            <Switch checked={settings.cleanupEnabled} onCheckedChange={(v) => updateSetting('cleanupEnabled', v)} />
          </SettingRow>
          {([
            ['cleanupFailures', 'settings.cleanupFailures', 2, 100],
            ['cleanupAfter', 'settings.cleanupAfter', 60, 2592000],
            ['cleanupCooldown', 'settings.cleanupCooldown', 60, 2592000],
          ] as const).map(([field, label, min, max]) => <SettingRow key={field} label={t(label)} error={getFieldError(field)}>
            <Input type="number" min={min} max={max} step={1} required disabled={!settings.cleanupEnabled}
              value={settings[field]} onChange={(e) => updateSetting(field, e.target.value)}
              className={cn('w-[160px]', changedFields.has(field) && 'border-primary', getFieldError(field) && 'border-destructive')} />
          </SettingRow>)}
          <div className="mt-4 space-y-2 text-sm text-muted-foreground" aria-live="polite">
            {cleanupStatus.error ? <p className="text-destructive">{t('settings.cleanupLoadError')} <Button type="button" variant="link" onClick={() => void cleanupStatus.refresh()}>{t('settings.cleanupRetry')}</Button></p>
              : cleanupStatus.loading && !cleanupStatus.data ? <p>{t('settings.cleanupLoading')}</p>
              : cleanupStatus.data?.lastRun && !cleanupStatus.data.lastRun.startsWith('0001') ? <>
                <p>{t('settings.cleanupLast', { time: new Date(cleanupStatus.data.lastRun).toLocaleString(), removed: cleanupStatus.data.removed, protected: cleanupStatus.data.protected })}</p>
                {cleanupStatus.data.error && <p className="text-destructive">{t('settings.cleanupFailed')}: {cleanupStatus.data.error}</p>}
              </> : <p>{t('settings.cleanupNotRun')}</p>}
          </div>
        </SettingsSection>

        {/* Source Refresh */}
        <SettingsSection
          icon={RefreshCw}
          id="settings-refresh"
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
          id="settings-geoip"
          title={t('settings.secGeoipTitle')}
          description={t('settings.secGeoipDesc')}
          onReset={() => resetSection(['enableGeoIP', 'geoIPDatabase'])}
          needsReload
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
                <Select value={settings.geoIPDatabase} onValueChange={(value) => updateSetting('geoIPDatabase', value as GeoIPDatabase)}>
                  <SelectTrigger className={cn("w-[220px]", changedFields.has('geoIPDatabase') && "border-primary")}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="maxmind">{t('settings.geoipLocal')}</SelectItem>
                    <SelectItem value="ipinfo">IPinfo</SelectItem>
                    <SelectItem value="ip2location">IP2Location.io</SelectItem>
                  </SelectContent>
                </Select>
              </SettingRow>
              <p className="text-sm text-muted-foreground">
                {t(settings.geoIPDatabase === 'maxmind' ? 'settings.geoipLocalDesc' : 'settings.geoipOnlineDesc')}
                {settings.geoIPDatabase === 'ip2location' && <>{' '}<a href="https://www.ip2location.io/" target="_blank" rel="noreferrer" className="underline underline-offset-4">IP Geolocation by IP2Location.io</a></>}
              </p>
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
                <div className="flex flex-wrap items-center gap-2">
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
              <Info className="h-3 w-3 shrink-0" />
              {t('settings.apiKeysHint')}
            </p>

            {!isAdmin ? (
              <div className="py-8 text-center">
                <p className="text-sm font-medium text-muted-foreground">{t('settings.apiKeysNoPermission')}</p>
                <p className="mt-1 text-xs text-muted-foreground">{t('settings.apiKeysNoPermissionDesc')}</p>
              </div>
            ) : (
              <EntryKeysPanel key={keysRevision} />
            )}
          </div>
        </div>

        {/* Config Import/Export (G3) */}
        <SettingsSection
          icon={FileWarning}
          id="settings-configio"
          title={t('settings.secConfigIoTitle')}
          description={t('settings.secConfigIoDesc')}
        >
          <SettingRow
            label={t('settings.configExport')}
            description={t('settings.configExportDesc')}
          >
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                className="h-9 gap-2"
                onClick={() => handleExportConfig(false)}
                disabled={exporting || !isAdmin}
              >
                {exporting ? <Loader2 className="h-4 w-4 animate-spin" /> : <Download className="h-4 w-4" />}
                {t('settings.configExportRedacted')}
              </Button>
              <Button
                variant="outline"
                size="sm"
                className="h-9 gap-2"
                onClick={() => setShowExportSecretsDialog(true)}
                disabled={exporting || !isAdmin}
              >
                {t('settings.configExportSecrets')}
              </Button>
            </div>
          </SettingRow>
          <SettingRow
            label={t('settings.configImport')}
            description={t('settings.configImportDesc')}
          >
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                className="h-9 gap-2"
                onClick={handlePickImport}
                disabled={importing || !isAdmin}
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
          id="settings-backup"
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
              disabled={backing || !isAdmin}
            >
              {backing ? <Loader2 className="h-4 w-4 animate-spin" /> : <Download className="h-4 w-4" />}
              {t('settings.backup')}
            </Button>
          </SettingRow>
          <SettingRow
            label={t('settings.restore')}
            description={t('settings.restoreDesc')}
          >
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                className="h-9 gap-2"
                onClick={handlePickRestore}
                disabled={restoring || !isAdmin}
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
            </fieldset>
          </>
        )}
      </div>

      {/* Import confirm dialog */}
      <AlertDialog open={showImportDialog} onOpenChange={open => { if (!importBusy.current) setShowImportDialog(open) }}>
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
              disabled={importing || !isAdmin}
            >
              {t('common.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault()
                handleConfirmImport()
              }}
              disabled={importing || !isAdmin}
            >
              {importing ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
              {t('settings.configImportConfirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Restore confirm dialog */}
      <AlertDialog open={showRestoreDialog} onOpenChange={open => { if (!restoreBusy.current) setShowRestoreDialog(open) }}>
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
              disabled={restoring || !isAdmin}
            >
              {t('common.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault()
                handleConfirmRestore()
              }}
              disabled={restoring || !isAdmin}
            >
              {restoring ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
              {t('settings.restoreConfirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* API key delete confirm dialog */}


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
              disabled={exporting || !isAdmin}
            >
              {exporting ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
              {t('settings.configExportSecrets')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>


    </AppShell>
  )
}
