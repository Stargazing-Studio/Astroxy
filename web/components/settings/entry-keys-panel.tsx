'use client'

import { Hint } from '@/components/ui/hint'
import { ValidatedForm } from '@/components/ui/validated-form'
import { useEffect, useId, useRef, useState } from 'react'
import { Copy, Eye, EyeOff, Key, Loader2, Plus, RefreshCw, Trash2 } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { api, ApiError } from '@/lib/api'
import type { APIKeyConfig } from '@/lib/types'
import { useI18n } from '@/lib/i18n'

type KeyOperation = { kind: 'delete'; name: string } | { kind: 'add' | 'replace'; name: string; key: string }

export function EntryKeysPanel() {
  const { t } = useI18n()
  const id = useId()
  const [keys, setKeys] = useState<APIKeyConfig[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<{ forbidden: boolean; message: string } | null>(null)
  const [refresh, setRefresh] = useState(0)
  const [name, setName] = useState('')
  const [key, setKey] = useState('')
  const [revealed, setRevealed] = useState(new Set<string>())
  const [pending, setPending] = useState<KeyOperation | null>(null)
  const [busy, setBusy] = useState(false)
  const writing = useRef(false)
  const mounted = useRef(false)

  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError(null)
    api.entryKeys.list(controller.signal).then(result => {
      if (!controller.signal.aborted) setKeys(result.keys)
    }).catch(err => {
      if (controller.signal.aborted) return
      setError({ forbidden: err instanceof ApiError && (err.status === 401 || err.status === 403), message: err instanceof Error ? err.message : '' })
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false)
    })
    return () => controller.abort()
  }, [refresh])

  const execute = async (operation: KeyOperation) => {
    if (writing.current) return
    writing.current = true
    setBusy(true)
    try {
      if (operation.kind === 'delete') {
        await api.entryKeys.remove(operation.name)
        if (!mounted.current) return
        setKeys(current => current.filter(item => item.name !== operation.name))
        toast.success(t('settings.apiKeyDeletedTitle'))
      } else {
        const saved = await api.entryKeys.create({ name: operation.name, key: operation.key, replace: operation.kind === 'replace' })
        if (!mounted.current) return
        setKeys(current => [...current.filter(item => item.name !== saved.name), saved])
        setName('')
        setKey('')
        toast.success(t(operation.kind === 'replace' ? 'settings.apiKeyReplaced' : 'settings.apiKeyAddedTitle'))
      }
      setRevealed(current => {
        const next = new Set(current)
        next.delete(operation.name)
        return next
      })
      setPending(null)
    } catch (err) {
      if (!mounted.current) return
      toast.error(t(operation.kind === 'delete' ? 'settings.apiKeyDeleteFailed' : 'settings.apiKeyAddFailed'), {
        description: err instanceof Error ? err.message : undefined,
      })
    } finally {
      writing.current = false
      if (mounted.current) setBusy(false)
    }
  }

  const copyKey = async (value: string) => {
    try {
      await navigator.clipboard.writeText(value)
      toast.success(t('settings.apiKeyCopied'))
    } catch {
      toast.error(t('settings.apiKeyCopyFailed'))
    }
  }

  if (error?.forbidden) return <div className="py-8 text-center">
    <p className="text-sm font-medium text-muted-foreground">{t('settings.apiKeysNoPermission')}</p>
    <p className="mt-1 text-sm text-muted-foreground">{t('settings.apiKeysNoPermissionDesc')}</p>
  </div>

  return <>
    <ValidatedForm className="grid gap-3 border-b border-border pb-4 sm:grid-cols-[1fr_1fr_auto] sm:items-end" onSubmit={event => {
      event.preventDefault()
      if (loading || error || writing.current || !name.trim() || !key.trim()) return
      const operation: KeyOperation = { kind: keys.some(item => item.name.trim() === name.trim()) ? 'replace' : 'add', name: name.trim(), key: key.trim() }
      if (operation.kind === 'replace') setPending(operation)
      else void execute(operation)
    }}>
      <div className="min-w-0 space-y-1">
        <label htmlFor={`${id}-name`} className="text-sm font-medium">{t('settings.apiKeyName')}</label>
        <Input id={`${id}-name`} value={name} onChange={event => setName(event.target.value)} disabled={busy || loading || !!error} placeholder={t('settings.apiKeyNamePlaceholder')} autoComplete="off" />
      </div>
      <div className="min-w-0 space-y-1">
        <label htmlFor={`${id}-key`} className="text-sm font-medium">{t('settings.apiKeyKey')}</label>
        <Input id={`${id}-key`} value={key} onChange={event => setKey(event.target.value)} disabled={busy || loading || !!error} type="password" autoComplete="new-password" placeholder={t('settings.apiKeyKeyPlaceholder')} className="font-mono" />
      </div>
      <Button type="submit" disabled={busy || loading || !!error || !name.trim() || !key.trim()} className="gap-2">
        {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Plus className="h-4 w-4" />}
        {t('settings.addApiKey')}
      </Button>
    </ValidatedForm>

    {error ? <div className="py-6 text-center">
      <p className="text-sm text-destructive">{t('settings.apiKeysLoadFailed')}</p>
      {error.message && <p className="mt-1 text-sm text-muted-foreground">{error.message}</p>}
      <Button variant="outline" className="mt-3" onClick={() => setRefresh(value => value + 1)}>{t('common.retry')}</Button>
    </div> : loading ? <div className="flex justify-center py-8" aria-label={t('common.loading')}><Loader2 className="h-5 w-5 animate-spin text-muted-foreground" /></div> : <>
      <div className="flex justify-end pt-3">
        <Button variant="ghost" size="sm" disabled={busy} onClick={() => setRefresh(value => value + 1)} className="gap-2"><RefreshCw className="h-4 w-4" />{t('settings.refreshApiKeys')}</Button>
      </div>
      {keys.length === 0 ? <div className="py-6 text-center">
        <p className="text-sm font-medium text-muted-foreground">{t('settings.apiKeyEmpty')}</p>
        <p className="mt-1 text-sm text-muted-foreground">{t('settings.apiKeyEmptyDesc')}</p>
      </div> : <div className="divide-y divide-border">{keys.map(item => <div key={item.name} className="flex items-center gap-2 py-3">
        <Key className="h-4 w-4 shrink-0 text-muted-foreground" />
        <div className="min-w-0 flex-1">
          <Hint content={item.name}><p tabIndex={0} className="truncate text-sm font-medium" >{item.name}</p></Hint>
          <p className="break-all font-mono text-sm text-muted-foreground">{item.key ? (revealed.has(item.name) ? item.key : '••••••••••••') : t('clients.hashedKey')}</p>
        </div>
        <Button variant="ghost" size="icon" className="h-9 w-9 shrink-0" disabled={!item.key} aria-label={t(revealed.has(item.name) ? 'settings.hideApiKey' : 'settings.showApiKey', { name: item.name })} onClick={() => setRevealed(current => {
          const next = new Set(current)
          if (next.has(item.name)) next.delete(item.name)
          else next.add(item.name)
          return next
        })}>{revealed.has(item.name) ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}</Button>
        <Button variant="ghost" size="icon" className="h-9 w-9 shrink-0" disabled={!item.key} aria-label={t('settings.copyApiKey', { name: item.name })} onClick={() => { void copyKey(item.key) }}><Copy className="h-4 w-4" /></Button>
        <Button variant="ghost" size="icon" className="h-9 w-9 shrink-0 text-destructive hover:text-destructive" disabled={busy} aria-label={t('settings.deleteApiKey', { name: item.name })} onClick={() => setPending({ kind: 'delete', name: item.name })}><Trash2 className="h-4 w-4" /></Button>
      </div>)}</div>}
    </>}

    <AlertDialog open={!!pending} onOpenChange={open => { if (!open && !writing.current) setPending(null) }}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t(pending?.kind === 'delete' ? 'settings.apiKeyDeleteDialogTitle' : 'settings.apiKeyReplaceTitle')}</AlertDialogTitle>
          <AlertDialogDescription>{t(pending?.kind === 'delete' ? 'settings.apiKeyDeleteDialogDesc' : 'settings.apiKeyReplaceDesc', { name: pending?.name || '' })}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>{t('common.cancel')}</AlertDialogCancel>
          <AlertDialogAction disabled={busy} onClick={event => { event.preventDefault(); if (pending) void execute(pending) }} className="gap-2 bg-destructive text-white hover:bg-destructive/90">
            {busy && <Loader2 className="h-4 w-4 animate-spin" />}
            {t(pending?.kind === 'delete' ? 'common.delete' : 'settings.replaceApiKey')}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  </>
}
