'use client'

import { useEffect, useMemo, useState } from 'react'
import { useRouter } from 'next/navigation'
import { AppShell } from '@/components/app-shell'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { Badge } from '@/components/ui/badge'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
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
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { api, ApiError } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useAuth } from '@/lib/auth-context'
import { ManagedUser, UserRole } from '@/lib/types'
import { toast } from 'sonner'
import { cn } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { formatDateTimeI18n } from '@/lib/format-i18n'
import {
  Plus,
  RefreshCw,
  Loader2,
  KeyRound,
  ShieldCheck,
  ShieldOff,
  Trash2,
  Pencil,
  Copy,
} from 'lucide-react'
import QRCode from 'qrcode'

const ROLES: UserRole[] = ['admin', 'operator', 'viewer']

function roleLabel(t: (k: string) => string, role: string): string {
  if (role === 'admin') return t('users.roleAdmin')
  if (role === 'operator') return t('users.roleOperator')
  if (role === 'viewer') return t('users.roleViewer')
  return role
}

function roleVariant(role: string): 'default' | 'secondary' | 'outline' {
  if (role === 'admin') return 'default'
  if (role === 'operator') return 'secondary'
  return 'outline'
}

// Removed: the old formatDate() helper called toLocaleString() with no locale,
// so the "Created" column rendered in the host/browser default instead of the
// app's active locale. Callers now use formatDateTimeI18n(iso, locale) from
// lib/format-i18n.ts, which honors the zh-CN/en selection.

export default function UsersPage() {
  const { t, locale } = useI18n()
  const { username: currentUser, role, isAdmin } = useAuth()
  const router = useRouter()
  const usersFetch = useFetch(() => api.users.list(), [], { pollMs: 30000 })
  const users = useMemo(() => usersFetch.data?.items ?? [], [usersFetch.data])
  const total = usersFetch.data?.total ?? users.length

  const admins = users.filter((u) => u.role === 'admin' && !u.disabled).length
  const twofaCount = users.filter((u) => u.totpEnabled).length
  const disabledCount = users.filter((u) => u.disabled).length

  // --- create/edit dialog ---
  const [formOpen, setFormOpen] = useState(false)
  const [editing, setEditing] = useState<ManagedUser | null>(null)
  const [form, setForm] = useState({ username: '', password: '', role: 'viewer' as UserRole, disabled: false })
  const [formErrors, setFormErrors] = useState<Record<string, string>>({})
  const [saving, setSaving] = useState(false)

  // --- delete dialog ---
  const [deleteTarget, setDeleteTarget] = useState<ManagedUser | null>(null)
  const [deleting, setDeleting] = useState(false)

  // --- change-password dialog ---
  const [pwTarget, setPwTarget] = useState<ManagedUser | null>(null)
  const [newPassword, setNewPassword] = useState('')
  const [pwError, setPwError] = useState('')
  const [changingPw, setChangingPw] = useState(false)

  // --- 2FA enable flow (two-phase) ---
  // The dialog reuses one piece of state across both phases plus the backup-codes
  // reveal, switching on `twofaPhase`:
  //   'code'   → phase 1 returned { secret, otpauth_uri }; we render a QR and
  //              collect the 6-digit confirmation code.
  //   'backup' → phase 2 returned { ok, backup_codes }; we show them once.
  const [twofaTarget, setTwofaTarget] = useState<ManagedUser | null>(null)
  const [twofaPhase, setTwofaPhase] = useState<'code' | 'backup'>('code')
  const [twofaSecret, setTwofaSecret] = useState('')
  const [twofaUri, setTwofaUri] = useState('')
  const [twofaCode, setTwofaCode] = useState('')
  const [twofaError, setTwofaError] = useState('')
  const [twofaBusy, setTwofaBusy] = useState(false)
  const [backupCodes, setBackupCodes] = useState<string[]>([])
  const [qrDataUrl, setQrDataUrl] = useState('')

  // --- 2FA disable dialog ---
  const [disable2faTarget, setDisable2faTarget] = useState<ManagedUser | null>(null)
  const [disabling2fa, setDisabling2fa] = useState(false)

  const openCreate = () => {
    setEditing(null)
    setForm({ username: '', password: '', role: 'viewer', disabled: false })
    setFormErrors({})
    setFormOpen(true)
  }

  const openEdit = (u: ManagedUser) => {
    setEditing(u)
    setForm({ username: u.username, password: '', role: (u.role as UserRole) || 'viewer', disabled: u.disabled })
    setFormErrors({})
    setFormOpen(true)
  }

  const validateForm = (): boolean => {
    const errs: Record<string, string> = {}
    if (!editing) {
      if (!form.username.trim()) errs.username = t('users.usernameRequired')
      if (!form.password) errs.password = t('users.passwordRequired')
      else if (form.password.length < 8) errs.password = t('users.passwordTooShort')
    }
    setFormErrors(errs)
    return Object.keys(errs).length === 0
  }

  const handleSave = async () => {
    if (!validateForm()) return
    setSaving(true)
    try {
      if (editing) {
        await api.users.update(editing.id, { role: form.role, disabled: form.disabled })
        toast.success(t('users.updateSuccess', { name: editing.username }))
      } else {
        await api.users.create({ username: form.username, password: form.password, role: form.role, disabled: form.disabled })
        toast.success(t('users.createSuccess', { name: form.username }))
      }
      setFormOpen(false)
      usersFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : ''
      const key = editing ? 'users.updateFailed' : 'users.createFailed'
      toast.error(msg ? t(key, { msg }) : t(key))
    } finally {
      setSaving(false)
    }
  }

  const handleDelete = async () => {
    if (!deleteTarget) return
    setDeleting(true)
    try {
      await api.users.remove(deleteTarget.id)
      toast.success(t('users.deleteSuccess', { name: deleteTarget.username }))
      setDeleteTarget(null)
      usersFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : ''
      toast.error(msg ? t('users.deleteFailed', { msg }) : t('users.deleteFailed'))
    } finally {
      setDeleting(false)
    }
  }

  const handleChangePassword = async () => {
    if (!pwTarget) return
    if (!newPassword) {
      setPwError(t('users.newPasswordRequired'))
      return
    }
    if (newPassword.length < 8) {
      setPwError(t('users.newPasswordTooShort'))
      return
    }
    setChangingPw(true)
    try {
      await api.users.changePassword(pwTarget.id, newPassword)
      toast.success(t('users.changePasswordSuccess', { name: pwTarget.username }))
      setPwTarget(null)
      setNewPassword('')
      setPwError('')
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : ''
      setPwError(msg ? t('users.changePasswordFailed', { msg }) : t('users.changePasswordFailed'))
    } finally {
      setChangingPw(false)
    }
  }

  // --- 2FA enable: phase 1 (no code) → render QR; phase 2 (with code) → finalize ---
  const openEnable2FA = async (u: ManagedUser) => {
    setTwofaTarget(u)
    setTwofaPhase('code')
    setTwofaSecret('')
    setTwofaUri('')
    setTwofaCode('')
    setTwofaError('')
    setBackupCodes([])
    setQrDataUrl('')
    setTwofaBusy(true)
    try {
      // Phase 1: ask the backend to mint a provisional secret + otpauth URI.
      // The secret is stored on the user with TotpEnabled=false until phase 2.
      const res = await api.users.enable2FA(u.id)
      if ('secret' in res && res.secret) {
        setTwofaSecret(res.secret)
        setTwofaUri(res.otpauth_uri)
        // Render the otpauth URI as a PNG data URL for <img>. medium error
        // correction balances scannability with density for the ~60-char URI.
        try {
          const url = await QRCode.toDataURL(res.otpauth_uri, { errorCorrectionLevel: 'medium', margin: 2 })
          setQrDataUrl(url)
        } catch {
          // QR rendering is best-effort; the secret is always shown as text
          // so an operator can still type it into their authenticator.
          setQrDataUrl('')
        }
      } else {
        // Unexpected shape — treat as already enabled.
        setTwofaError(t('users.enable2faAlready'))
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : ''
      setTwofaError(msg ? t('users.enable2faFailed', { msg }) : t('users.enable2faFailed'))
    } finally {
      setTwofaBusy(false)
    }
  }

  const handleConfirmEnable2FA = async () => {
    if (!twofaTarget) return
    if (!twofaCode.trim()) {
      setTwofaError(t('users.enable2faCodeRequired'))
      return
    }
    setTwofaBusy(true)
    setTwofaError('')
    try {
      // Phase 2: validate the code against the provisional secret, finalize
      // TotpEnabled=true, and mint the one-time backup codes.
      const res = await api.users.enable2FA(twofaTarget.id, twofaCode.trim())
      if ('backup_codes' in res && Array.isArray(res.backup_codes)) {
        setBackupCodes(res.backup_codes)
        setTwofaPhase('backup')
        usersFetch.refresh()
      } else {
        setTwofaError(t('users.enable2faFailed'))
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : ''
      setTwofaError(msg ? t('users.enable2faFailed', { msg }) : t('users.enable2faFailed'))
    } finally {
      setTwofaBusy(false)
    }
  }

  const closeEnable2FA = () => {
    setTwofaTarget(null)
    setTwofaPhase('code')
    setTwofaSecret('')
    setTwofaUri('')
    setTwofaCode('')
    setTwofaError('')
    setBackupCodes([])
    setQrDataUrl('')
  }

  const copyBackupCodes = async () => {
    try {
      await navigator.clipboard.writeText(backupCodes.join('\n'))
      toast.success(t('users.backupCodesCopied'))
    } catch {
      // Clipboard may be unavailable (insecure context); silently no-op.
    }
  }

  const handleDisable2FA = async () => {
    if (!disable2faTarget) return
    setDisabling2fa(true)
    try {
      await api.users.disable2FA(disable2faTarget.id)
      toast.success(t('users.disable2faSuccess', { name: disable2faTarget.username }))
      setDisable2faTarget(null)
      usersFetch.refresh()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : ''
      toast.error(msg ? t('users.disable2faFailed', { msg }) : t('users.disable2faFailed'))
    } finally {
      setDisabling2fa(false)
    }
  }

  const isSelf = (u: ManagedUser) => currentUser !== '' && u.username === currentUser

  // Client-side admin gate. The backend already rejects non-admin /api/users
  // calls with 403; this avoids a confusing failed page for a viewer/operator
  // who navigates to /users directly. role is "" until the /auth/session
  // rehydrate completes, so we only redirect once identity is known and is
  // definitely not admin.
  useEffect(() => {
    if (currentUser !== '' && role !== '' && !isAdmin) {
      router.replace('/dashboard')
    }
  }, [currentUser, role, isAdmin, router])

  // Still rehydrating identity: a viewer/operator must never see the admin UI
  // (even briefly) before the redirect fires. currentUser/role are "" until
  // /auth/session resolves; show a skeleton instead of the admin page.
  if (currentUser === '' || role === '') {
    return (
      <AppShell title={t('nav.users')} subtitle={t('users.subtitle')}>
        <div className="space-y-6 animate-pulse">
          <div className="h-24 rounded-2xl bg-muted/40" />
          <div className="h-64 rounded-2xl bg-muted/40" />
        </div>
      </AppShell>
    )
  }

  if (!isAdmin) {
    return (
      <AppShell title={t('nav.users')} subtitle={t('users.subtitle')}>
        <div className="flex flex-col items-center justify-center py-24 text-center">
          <ShieldOff className="h-10 w-10 text-muted-foreground" />
          <p className="mt-4 text-sm font-medium text-foreground">{t('users.notAdminTitle')}</p>
          <p className="mt-1 text-xs text-muted-foreground">{t('users.notAdminDesc')}</p>
        </div>
      </AppShell>
    )
  }

  return (
    <AppShell title={t('nav.users')} subtitle={t('users.subtitle')}>
      <div className="space-y-6 animate-fade-in">
        {/* Summary */}
        <div className="rounded-2xl border border-border bg-card p-6">
          <div className="flex flex-wrap items-center justify-between gap-4">
            <div className="flex flex-wrap items-center gap-8">
              <div>
                <p className="text-sm text-muted-foreground">{t('users.totalUsers')}</p>
                <p className="mt-1 text-2xl font-semibold text-foreground">
                  {usersFetch.loading ? '…' : total}
                </p>
              </div>
              <div className="h-10 w-px bg-border" />
              <div>
                <p className="text-sm text-muted-foreground">{t('users.admins')}</p>
                <p className="mt-1 text-2xl font-semibold text-status-healthy">{admins}</p>
              </div>
              <div className="h-10 w-px bg-border" />
              <div>
                <p className="text-sm text-muted-foreground">{t('users.twofaEnabled')}</p>
                <p className="mt-1 text-2xl font-semibold text-foreground">{twofaCount}</p>
              </div>
              <div className="h-10 w-px bg-border" />
              <div>
                <p className="text-sm text-muted-foreground">{t('users.disabled')}</p>
                <p className="mt-1 text-2xl font-semibold text-status-unavailable">{disabledCount}</p>
              </div>
            </div>
            <div className="flex items-center gap-2">
              <Button variant="outline" className="gap-2" onClick={() => usersFetch.refresh()} disabled={usersFetch.loading}>
                <RefreshCw className={cn('h-4 w-4', usersFetch.loading && 'animate-spin')} />
                {t('users.refresh')}
              </Button>
              <Button className="gap-2" onClick={openCreate}>
                <Plus className="h-4 w-4" />
                {t('users.addUser')}
              </Button>
            </div>
          </div>
        </div>

        {/* Table */}
        <div className="rounded-2xl border border-border bg-card">
          {usersFetch.loading && users.length === 0 ? (
            <div className="flex items-center justify-center py-16">
              <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
            </div>
          ) : users.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-16 text-center">
              <p className="text-sm font-medium text-foreground">{t('users.noUsers')}</p>
              <p className="mt-1 text-sm text-muted-foreground">{t('users.noUsersDesc')}</p>
              <Button variant="outline" size="sm" className="mt-4" onClick={openCreate}>
                {t('users.addUser')}
              </Button>
            </div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('users.colUsername')}</TableHead>
                  <TableHead>{t('users.colRole')}</TableHead>
                  <TableHead>{t('users.col2FA')}</TableHead>
                  <TableHead>{t('users.colStatus')}</TableHead>
                  <TableHead>{t('users.colCreated')}</TableHead>
                  <TableHead className="text-right">{t('users.colActions')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {users.map((u) => (
                  <TableRow key={u.id}>
                    <TableCell className="font-medium">
                      {u.username}
                      {isSelf(u) && (
                        <Badge variant="outline" className="ml-2 text-[10px]">
                          {t('users.active')}
                        </Badge>
                      )}
                    </TableCell>
                    <TableCell>
                      <Badge variant={roleVariant(u.role)}>{roleLabel(t, u.role)}</Badge>
                    </TableCell>
                    <TableCell>
                      {u.totpEnabled ? (
                        <span className="inline-flex items-center gap-1 text-status-healthy">
                          <ShieldCheck className="h-4 w-4" />
                          {t('users.on')}
                        </span>
                      ) : (
                        <span className="inline-flex items-center gap-1 text-muted-foreground">
                          <ShieldOff className="h-4 w-4" />
                          {t('users.off')}
                        </span>
                      )}
                    </TableCell>
                    <TableCell>
                      {u.disabled ? (
                        <Badge variant="destructive">{t('users.inactive')}</Badge>
                      ) : (
                        <Badge variant="secondary">{t('users.active')}</Badge>
                      )}
                    </TableCell>
                    <TableCell className="text-muted-foreground">{formatDateTimeI18n(u.createdAt, locale)}</TableCell>
                    <TableCell className="text-right">
                      <div className="flex items-center justify-end gap-1">
                        {!u.totpEnabled && (
                          <Button
                            variant="ghost"
                            size="sm"
                            className="gap-1"
                            onClick={() => openEnable2FA(u)}
                            title={t('users.enable2fa')}
                          >
                            <ShieldCheck className="h-4 w-4" />
                          </Button>
                        )}
                        {u.totpEnabled && (
                          <Button
                            variant="ghost"
                            size="sm"
                            className="gap-1"
                            onClick={() => setDisable2faTarget(u)}
                            title={t('users.disable2fa')}
                          >
                            <ShieldOff className="h-4 w-4" />
                          </Button>
                        )}
                        <Button
                          variant="ghost"
                          size="sm"
                          className="gap-1"
                          onClick={() => {
                            setPwTarget(u)
                            setNewPassword('')
                            setPwError('')
                          }}
                          title={t('users.changePassword')}
                        >
                          <KeyRound className="h-4 w-4" />
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          className="gap-1"
                          onClick={() => openEdit(u)}
                          title={t('users.save')}
                        >
                          <Pencil className="h-4 w-4" />
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          className="gap-1 text-destructive hover:text-destructive"
                          onClick={() => setDeleteTarget(u)}
                          title={t('users.deleteConfirm')}
                          disabled={isSelf(u)}
                        >
                          <Trash2 className="h-4 w-4" />
                        </Button>
                      </div>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </div>
      </div>

      {/* Create / Edit dialog */}
      <Dialog open={formOpen} onOpenChange={(o) => !saving && setFormOpen(o)}>
        <DialogContent className="sm:max-w-[480px]">
          <DialogHeader>
            <DialogTitle>{editing ? t('users.editTitle') : t('users.addTitle')}</DialogTitle>
            <DialogDescription>{editing ? t('users.editDesc') : t('users.addDesc')}</DialogDescription>
          </DialogHeader>
          <div className="space-y-4 py-2">
            <div className="space-y-2">
              <label className="text-sm font-medium text-foreground">{t('users.usernameLabel')}</label>
              <Input
                placeholder={t('users.usernamePlaceholder')}
                value={form.username}
                onChange={(e) => {
                  setForm((p) => ({ ...p, username: e.target.value }))
                  if (formErrors.username) setFormErrors((p) => ({ ...p, username: '' }))
                }}
                disabled={!!editing}
                className={cn(formErrors.username && 'border-destructive')}
              />
              {formErrors.username && <p className="text-xs text-destructive">{formErrors.username}</p>}
            </div>
            {!editing && (
              <div className="space-y-2">
                <label className="text-sm font-medium text-foreground">{t('users.passwordLabel')}</label>
                <Input
                  type="password"
                  placeholder={t('users.passwordPlaceholder')}
                  value={form.password}
                  onChange={(e) => {
                    setForm((p) => ({ ...p, password: e.target.value }))
                    if (formErrors.password) setFormErrors((p) => ({ ...p, password: '' }))
                  }}
                  className={cn(formErrors.password && 'border-destructive')}
                />
                {formErrors.password && <p className="text-xs text-destructive">{formErrors.password}</p>}
              </div>
            )}
            <div className="space-y-2">
              <label className="text-sm font-medium text-foreground">{t('users.roleLabel')}</label>
              <Select value={form.role} onValueChange={(v) => setForm((p) => ({ ...p, role: v as UserRole }))}>
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {ROLES.map((r) => (
                    <SelectItem key={r} value={r}>
                      <div className="flex flex-col">
                        <span>{roleLabel(t, r)}</span>
                        <span className="text-xs text-muted-foreground">
                          {r === 'admin' ? t('users.roleAdminDesc') : r === 'operator' ? t('users.roleOperatorDesc') : t('users.roleViewerDesc')}
                        </span>
                      </div>
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="flex items-center justify-between rounded-lg border border-border p-4">
              <div>
                <p className="text-sm font-medium text-foreground">{t('users.disabledLabel')}</p>
                <p className="text-xs text-muted-foreground">{t('users.disabledHint')}</p>
              </div>
              <Switch checked={form.disabled} onCheckedChange={(v) => setForm((p) => ({ ...p, disabled: v }))} />
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setFormOpen(false)} disabled={saving}>
              {t('common.cancel')}
            </Button>
            <Button onClick={handleSave} disabled={saving}>
              {saving ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
              {saving ? (editing ? t('users.saving') : t('users.creating')) : editing ? t('users.save') : t('users.create')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Delete confirm */}
      <AlertDialog open={!!deleteTarget} onOpenChange={(o) => !deleting && !o && setDeleteTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('users.deleteTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {deleteTarget ? t('users.deleteDesc', { name: deleteTarget.username }) : ''}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{t('common.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              onClick={handleDelete}
              disabled={deleting}
              className="bg-destructive text-white hover:bg-destructive/90"
            >
              {deleting ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
              {deleting ? t('users.deleting') : t('users.deleteConfirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Change password */}
      <Dialog
        open={!!pwTarget}
        onOpenChange={(o) => {
          if (!changingPw && !o) {
            setPwTarget(null)
            setNewPassword('')
            setPwError('')
          }
        }}
      >
        <DialogContent className="sm:max-w-[440px]">
          <DialogHeader>
            <DialogTitle>{t('users.changePasswordTitle')}</DialogTitle>
            <DialogDescription>
              {pwTarget ? t('users.changePasswordDesc', { name: pwTarget.username }) : ''}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-2 py-2">
            <label className="text-sm font-medium text-foreground">{t('users.newPasswordLabel')}</label>
            <Input
              type="password"
              placeholder={t('users.newPasswordPlaceholder')}
              value={newPassword}
              onChange={(e) => {
                setNewPassword(e.target.value)
                if (pwError) setPwError('')
              }}
              className={cn(pwError && 'border-destructive')}
            />
            {pwError && <p className="text-xs text-destructive">{pwError}</p>}
          </div>
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => {
                setPwTarget(null)
                setNewPassword('')
                setPwError('')
              }}
              disabled={changingPw}
            >
              {t('common.cancel')}
            </Button>
            <Button onClick={handleChangePassword} disabled={changingPw}>
              {changingPw ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
              {changingPw ? t('users.changing') : t('users.change')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Enable 2FA (QR → code → backup codes) */}
      <Dialog
        open={!!twofaTarget}
        onOpenChange={(o) => {
          if (!twofaBusy && !o) closeEnable2FA()
        }}
      >
        <DialogContent className="sm:max-w-[440px]">
          <DialogHeader>
            <DialogTitle>
              {twofaPhase === 'backup' ? t('users.backupCodesTitle') : t('users.enable2faTitle')}
            </DialogTitle>
            <DialogDescription>
              {twofaPhase === 'backup' ? t('users.backupCodesDesc') : t('users.enable2faDesc')}
            </DialogDescription>
          </DialogHeader>

          {twofaPhase === 'code' && (
            <div className="space-y-4 py-2">
              {twofaBusy && !qrDataUrl ? (
                <div className="flex items-center justify-center py-8">
                  <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
                </div>
              ) : (
                <>
                  {qrDataUrl ? (
                    <div className="flex justify-center">
                      {/* eslint-disable-next-line @next/next/no-img-element */}
                      <img
                        src={qrDataUrl}
                        alt={t('users.enable2faQrAlt')}
                        className="h-48 w-48 rounded-lg border border-border"
                      />
                    </div>
                  ) : null}
                  <div className="space-y-1">
                    <p className="text-sm font-medium text-foreground">{t('users.enable2faSecret')}</p>
                    <code className="block w-full break-all rounded-md bg-muted px-3 py-2 font-mono text-xs">
                      {twofaSecret}
                    </code>
                  </div>
                  <div className="space-y-2">
                    <label className="text-sm font-medium text-foreground">{t('users.enable2faCodeLabel')}</label>
                    <Input
                      type="text"
                      inputMode="numeric"
                      autoComplete="one-time-code"
                      placeholder={t('users.enable2faCodePlaceholder')}
                      value={twofaCode}
                      onChange={(e) => {
                        setTwofaCode(e.target.value)
                        if (twofaError) setTwofaError('')
                      }}
                      className={cn('text-center text-lg tracking-[0.3em]', twofaError && 'border-destructive')}
                    />
                    {twofaError && <p className="text-xs text-destructive">{twofaError}</p>}
                  </div>
                </>
              )}
            </div>
          )}

          {twofaPhase === 'backup' && (
            <div className="space-y-4 py-2">
              <div className="grid grid-cols-2 gap-2">
                {backupCodes.map((c, i) => (
                  <code
                    key={i}
                    className="block rounded-md bg-muted px-3 py-2 text-center font-mono text-xs"
                  >
                    {c}
                  </code>
                ))}
              </div>
            </div>
          )}

          <DialogFooter>
            {twofaPhase === 'code' ? (
              <>
                <Button variant="outline" onClick={closeEnable2FA} disabled={twofaBusy}>
                  {t('common.cancel')}
                </Button>
                <Button onClick={handleConfirmEnable2FA} disabled={twofaBusy || !twofaCode}>
                  {twofaBusy ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
                  {twofaBusy ? t('users.enabling') : t('users.enable2faConfirm')}
                </Button>
              </>
            ) : (
              <>
                <Button variant="outline" className="gap-1" onClick={copyBackupCodes}>
                  <Copy className="h-4 w-4" />
                  {t('users.backupCodesCopy')}
                </Button>
                <Button onClick={closeEnable2FA}>{t('users.backupCodesDone')}</Button>
              </>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Disable 2FA confirm */}
      <AlertDialog open={!!disable2faTarget} onOpenChange={(o) => !disabling2fa && !o && setDisable2faTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('users.disable2faTitle')}</AlertDialogTitle>
            <AlertDialogDescription>{t('users.disable2faDesc')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={disabling2fa}>{t('common.cancel')}</AlertDialogCancel>
            <AlertDialogAction onClick={handleDisable2FA} disabled={disabling2fa}>
              {disabling2fa ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
              {disabling2fa ? t('users.disabling') : t('users.disable2faConfirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </AppShell>
  )
}
