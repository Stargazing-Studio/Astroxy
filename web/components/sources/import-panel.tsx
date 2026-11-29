'use client'

import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { useEffect, useRef, useState } from 'react'
import { useRouter } from 'next/navigation'
import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import { cn } from '@/lib/utils'
import { toast } from 'sonner'
import { api, ApiError } from '@/lib/api'
import { ImportParseResult, ImportResult } from '@/lib/types'
import { useI18n } from '@/lib/i18n'
import {
  Upload,
  FileText,
  FileCode,
  FileJson,
  FileSpreadsheet,
  Loader2,
  CheckCircle,
  AlertCircle,
  Download,
  ArrowRight,
  XCircle,
  Check,
} from 'lucide-react'

const supportedFormats = [
  { icon: FileText, labelKey: 'freeText.mode', hintKey: 'freeText.hint', id: 'free-text' },
  { icon: FileText, labelKey: 'importPanel.formatRaw', hintKey: 'importPanel.formatRawHint', id: 'raw' },
  { icon: FileCode, labelKey: 'importPanel.formatBase64', hintKey: 'importPanel.formatBase64Hint', id: 'base64' },
  { icon: FileText, labelKey: 'importPanel.formatClash', hintKey: 'importPanel.formatClashHint', id: 'clash' },
  { icon: FileJson, labelKey: 'importPanel.formatJson', hintKey: 'importPanel.formatJsonHint', id: 'json' },
  { icon: FileSpreadsheet, labelKey: 'importPanel.formatCsv', hintKey: 'importPanel.formatCsvHint', id: 'csv' },
]

interface ParsedResult {
  existing?: number
  preview?: ImportParseResult['preview']
  detectedFormat?: string
  valid: number
  invalid: number
  duplicate: number
  errors: { line: number; content: string; reason: string }[]
}

interface ImportResultDisplay {
  success: boolean
  message: string
  parsed?: ParsedResult
  imported?: number
  batchID?: string
}

export function ImportPanel({ readOnly = false }: { readOnly?: boolean }) {
  const router = useRouter()
  const { t } = useI18n()
  const [content, setContent] = useState('')
  const [mode, setMode] = useState('auto')
  const [bareScheme, setBareScheme] = useState('http')
  const [isImporting, setIsImporting] = useState(false)
  const [isParsing, setIsParsing] = useState(false)
  const [isStartingCheck, setIsStartingCheck] = useState(false)
  const [checkError, setCheckError] = useState<string | null>(null)
  const [checkJobID, setCheckJobID] = useState<string | null>(null)
  const parseRequest = useRef<AbortController | null>(null)
  useEffect(() => () => { parseRequest.current?.abort() }, [])
  const [detectedFormat, setDetectedFormat] = useState<string | null>(null)
  const [parsedResult, setParsedResult] = useState<ParsedResult | null>(null)
  const [importResult, setImportResult] = useState<ImportResultDisplay | null>(null)

  // Detect format when content changes
  const detectFormat = (text: string) => {
    if (!text.trim()) {
      setDetectedFormat(null)
      return
    }

    const trimmed = text.trim()
    
    // Check for Base64
    if (/^[A-Za-z0-9+/=]+$/.test(trimmed.replace(/\s/g, ''))) {
      setDetectedFormat('base64')
      return
    }
    
    // Check for JSON
    if (trimmed.startsWith('{') || trimmed.startsWith('[')) {
      try {
        JSON.parse(trimmed)
        setDetectedFormat('json')
        return
      } catch {
        // Not valid JSON
      }
    }
    
    // Check for YAML (Clash)
    if (trimmed.includes('proxies:') || trimmed.includes('proxy-groups:')) {
      setDetectedFormat('clash')
      return
    }
    
    // Check for CSV
    if (trimmed.includes(',') && trimmed.split('\n')[0].split(',').length > 2) {
      setDetectedFormat('csv')
      return
    }
    
    // Default to raw URI
    setDetectedFormat('raw')
  }

  const invalidatePreview = () => {
    parseRequest.current?.abort()
    parseRequest.current = null
    setIsParsing(false)
    setParsedResult(null)
    setImportResult(null)
    setCheckError(null)
    setCheckJobID(null)
  }

  const handleParse = async () => {
    if (readOnly || !content.trim()) return

    if (new TextEncoder().encode(content).length > 2 * 1024 * 1024) { toast.error(t('freeText.tooLarge')); return }
    setIsParsing(true)
    setParsedResult(null)
    setImportResult(null)

    parseRequest.current?.abort()
    const controller = new AbortController()
    parseRequest.current = controller

    try {
      const res: ImportParseResult = await api.importer.parse(content, mode, controller.signal, mode === 'free-text' ? bareScheme : undefined)
      if (controller.signal.aborted) return
      setParsedResult({
        detectedFormat: res.detectedFormat,
        valid: res.valid,
        existing: res.existing,
        preview: res.preview,
        invalid: res.invalid,
        duplicate: res.duplicate,
        errors: res.errors || [],
      })
      // Update detected format from the server's detection.
      if (res.detectedFormat) setDetectedFormat(res.detectedFormat)
    } catch (err) {
      if (controller.signal.aborted) return
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('importPanel.parseFailed')
      toast.error(t('importPanel.parseFailed'), { description: msg })
    } finally {
      if (parseRequest.current === controller) {
        parseRequest.current = null
        setIsParsing(false)
      }
    }
  }

  const handleImport = async () => {
    if (readOnly || !parsedResult || isImporting) return

    setIsImporting(true)

    try {
      const res: ImportResult = await api.importer.import(content, mode === 'free-text' ? mode : detectedFormat || undefined, mode === 'free-text' ? bareScheme : undefined)
      setImportResult({
        success: true,
        message: t('importPanel.importCompleted'),
        parsed: parsedResult,
        imported: res.imported,
        batchID: res.batchID,
      })

      toast.success(t('importPanel.importCompletedToast'), {
        description: t('importPanel.importedDesc', { count: res.imported }),
      })
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('importPanel.importFailed')
      setImportResult({
        success: false,
        message: msg,
        imported: 0,
      })
      toast.error(t('importPanel.importFailed'), { description: msg })
    } finally {
      setIsImporting(false)
    }
  }

  const handleReset = () => {
    setContent('')
    setParsedResult(null)
    setImportResult(null)
    setDetectedFormat(null)
    setCheckError(null)
    setCheckJobID(null)
  }

  const handleCheck = async () => {
    if (readOnly || isStartingCheck || !importResult?.batchID) return
    setIsStartingCheck(true)
    setCheckError(null)
    try {
      const job = await api.check.start(importResult.batchID)
      setCheckJobID(job.job_id)
      window.dispatchEvent(new CustomEvent('check:started', { detail: job.job_id }))
    } catch (err) {
      setCheckError(err instanceof ApiError && err.status === 409 ? t('importPanel.checkBusy') : err instanceof ApiError && err.status === 410 ? t('importPanel.batchExpired') : err instanceof Error ? err.message : t('importPanel.checkFailed'))
    } finally { setIsStartingCheck(false) }
  }

  return (
    <div className="space-y-6">
      {/* Import area */}
      <div className="rounded-2xl border border-border bg-card p-6">
        <h3 className="text-sm font-medium text-foreground">{t('importPanel.importTitle')}</h3>
        <p className="mt-1 text-xs text-muted-foreground">
          {t('importPanel.importDesc')}
        </p>

        <div className="mt-4 flex flex-wrap gap-4">
          <label className="grid gap-1.5 text-sm">
            {t('freeText.format')}
            <ChoiceSelect value={mode} onValueChange={value => { invalidatePreview(); setMode(value); setDetectedFormat(value === 'auto' ? null : value) }} disabled={readOnly || isImporting || isStartingCheck} className="h-10 rounded-md border border-input bg-background px-3 text-base sm:text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
              <ChoiceOption value="auto">{t('freeText.auto')}</ChoiceOption>
              {supportedFormats.map(f => <ChoiceOption key={f.id} value={f.id}>{t(f.labelKey)}</ChoiceOption>)}
            </ChoiceSelect>
          </label>
          {mode === 'free-text' && <label className="grid gap-1.5 text-sm">
            {t('freeText.protocol')}
            <ChoiceSelect value={bareScheme} onValueChange={value => { invalidatePreview(); setBareScheme(value) }} disabled={readOnly || isImporting || isStartingCheck} className="h-10 rounded-md border border-input bg-background px-3 text-base sm:text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
              <ChoiceOption value="http">HTTP</ChoiceOption><ChoiceOption value="socks5">SOCKS5</ChoiceOption>
            </ChoiceSelect>
          </label>}
        </div>
        {mode === 'free-text' && <p className="mt-2 text-sm text-muted-foreground">{t('freeText.description')}</p>}
        <Textarea
          value={content}
          aria-label={t('importPanel.importTitle')}
          onChange={(e) => {
            parseRequest.current?.abort()
            parseRequest.current = null
            setIsParsing(false)
            setContent(e.target.value)
            if (mode === 'auto') detectFormat(e.target.value)
            setParsedResult(null)
            setImportResult(null)
            setCheckError(null)
            setCheckJobID(null)
          }}
          placeholder={t('importPanel.placeholder')}
          className="mt-4 h-[200px] resize-y font-mono text-base sm:text-sm"
          disabled={readOnly || isImporting || isStartingCheck}
        />

        <div className="mt-4 flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-4">
            <span className="text-xs text-muted-foreground">
              {t('importPanel.linesCount', { count: content.trim().split('\n').filter(l => l.trim()).length })}
            </span>
            {detectedFormat && (
              <span className="flex items-center gap-1.5 text-xs text-primary">
                <Check className="h-3 w-3" />
                {t('importPanel.detected', { format: supportedFormats.find(f => f.id === detectedFormat)?.labelKey ? t(supportedFormats.find(f => f.id === detectedFormat)!.labelKey) : t('common.unknown') })}
              </span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={handleReset}
              disabled={!content || isImporting || isParsing || isStartingCheck}
            >
              {t('importPanel.clear')}
            </Button>
            {!parsedResult ? (
              <Button
                size="sm"
                onClick={handleParse}
                disabled={readOnly || !content.trim() || isParsing}
                className="gap-2"
              >
                {isParsing ? (
                  <>
                    <Loader2 className="h-4 w-4 animate-spin" />
                    {t('importPanel.parsing')}
                  </>
                ) : (
                  t('importPanel.parse')
                )}
              </Button>
            ) : (
              <Button
                size="sm"
                onClick={handleImport}
                disabled={readOnly || isImporting || parsedResult.valid - (parsedResult.existing ?? 0) === 0 || importResult?.success}
                className="gap-2"
              >
                {isImporting ? (
                  <>
                    <Loader2 className="h-4 w-4 animate-spin" />
                    {t('importPanel.importing')}
                  </>
                ) : (
                  <>
                    <Upload className="h-4 w-4" />
                    {t('importPanel.importN', { count: parsedResult.valid - (parsedResult.existing ?? 0) })}
                  </>
                )}
              </Button>
            )}
          </div>
        </div>

        {isParsing && <p role="status" className="mt-4 flex items-center gap-2 text-sm text-muted-foreground"><Loader2 className="h-4 w-4 animate-spin" />{t('importPanel.parsingContent')}</p>}

        {/* Parse results */}
        {parsedResult && !importResult && (
          <div className="mt-4 space-y-4 animate-fade-in">
            <div className="grid grid-cols-3 gap-4">
              <div className="rounded-lg border border-status-healthy/20 bg-status-healthy/5 p-3">
                <div className="flex items-center gap-2">
                  <CheckCircle className="h-4 w-4 text-status-healthy" />
                  <span className="text-xs text-muted-foreground">{t('importPanel.valid')}</span>
                </div>
                <p className="mt-1 text-lg font-semibold text-status-healthy">
                  {parsedResult.valid}
                </p>
              </div>
              <div className="rounded-lg border border-status-unavailable/20 bg-status-unavailable/5 p-3">
                <div className="flex items-center gap-2">
                  <XCircle className="h-4 w-4 text-status-unavailable" />
                  <span className="text-xs text-muted-foreground">{t('importPanel.invalid')}</span>
                </div>
                <p className="mt-1 text-lg font-semibold text-status-unavailable">
                  {parsedResult.invalid}
                </p>
              </div>
              <div className="rounded-lg border border-status-pending/20 bg-status-pending/5 p-3">
                <div className="flex items-center gap-2">
                  <AlertCircle className="h-4 w-4 text-status-pending" />
                  <span className="text-xs text-muted-foreground">{t('importPanel.duplicate')}</span>
                </div>
                <p className="mt-1 text-lg font-semibold text-status-pending">
                  {parsedResult.duplicate}
                </p>
              </div>
            </div>

            {mode === 'free-text' && <p role="status" className="text-sm text-muted-foreground">{t('freeText.existing', { count: parsedResult.existing ?? 0 })}</p>}
            {Boolean(parsedResult.preview?.length) && <div className="overflow-x-auto rounded-lg border border-border">
              <table className="w-full text-left text-sm">
                <caption className="p-3 text-left text-muted-foreground">{t('freeText.preview', { shown: parsedResult.preview!.length, total: parsedResult.valid })}</caption>
                <thead className="bg-muted"><tr><th className="px-3 py-2">{t('freeText.address')}</th><th className="px-3 py-2">{t('freeText.protocolColumn')}</th><th className="px-3 py-2">{t('freeText.state')}</th></tr></thead>
                <tbody>{parsedResult.preview!.map(node => <tr key={node.id} className="border-t border-border"><td className="px-3 py-2 font-mono">{node.host.includes(':') ? `[${node.host}]` : node.host}:{node.port}</td><td className="px-3 py-2">{node.scheme.toUpperCase()}</td><td className="px-3 py-2">{t(node.existing ? 'freeText.known' : 'freeText.new')}</td></tr>)}</tbody>
              </table>
            </div>}
            {/* Error details */}
            {parsedResult.errors.length > 0 && (
              <div className="rounded-lg border border-status-unavailable/20 bg-status-unavailable/5 p-4">
                <p className="text-sm font-medium text-status-unavailable mb-2">
                  {t('importPanel.invalidEntries', { count: parsedResult.errors.length })}
                </p>
                <div className="space-y-2 max-h-[120px] overflow-y-auto">
                  {parsedResult.errors.map((error, i) => (
                    <div key={i} className="text-xs">
                      <span className="text-muted-foreground">{t('importPanel.line', { n: error.line })}:</span>{' '}
                      <span className="text-status-unavailable">{error.reason}</span>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}

        {/* Import result */}
        {importResult && (
          <div className="mt-4 animate-fade-in">
            <div
              className={cn(
                'flex items-start gap-3 rounded-lg p-4',
                importResult.success
                  ? 'border border-status-healthy/20 bg-status-healthy/5'
                  : 'border border-status-unavailable/20 bg-status-unavailable/5'
              )}
            >
              {importResult.success ? (
                <CheckCircle className="h-5 w-5 shrink-0 text-status-healthy" />
              ) : (
                <AlertCircle className="h-5 w-5 shrink-0 text-status-unavailable" />
              )}
              <div className="flex-1">
                <p
                  className={cn(
                    'text-sm font-medium',
                    importResult.success ? 'text-status-healthy' : 'text-status-unavailable'
                  )}
                >
                  {importResult.message}
                </p>
                {importResult.success && <p className="mt-1 text-sm text-muted-foreground">
                  {t('importPanel.addedToPool', { count: importResult.imported ?? 0 })}
                </p>}
                <div className="mt-3 flex flex-wrap items-center gap-2">
                  <Button size="sm" variant="outline" onClick={handleReset} disabled={isStartingCheck}>
                    {t('importPanel.importMore')}
                  </Button>
                  {importResult.success && <Button size="sm" onClick={() => router.push(importResult.batchID ? `/nodes?batch=${encodeURIComponent(importResult.batchID)}` : '/nodes')} className="gap-2">
                    {t(importResult.batchID ? 'importPanel.viewBatch' : 'importPanel.goToNodes')}
                    <ArrowRight className="h-3 w-3" />
                  </Button>}
                  {importResult.success && importResult.batchID && !readOnly && <Button size="sm" variant="outline" onClick={handleCheck} disabled={isStartingCheck || !!checkJobID}>
                    {isStartingCheck && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
                    {t('importPanel.checkBatch')}
                  </Button>}
                </div>
                {checkJobID && <p role="status" className="mt-2 text-sm">{t('importPanel.checkStarted')}</p>}
                {checkError && <p role="alert" className="mt-2 break-words text-sm text-destructive">{checkError}</p>}
              </div>
            </div>
          </div>
        )}
      </div>

      {/* Supported formats */}
      <div className="rounded-2xl border border-border bg-card p-6">
        <h3 className="text-sm font-medium text-foreground">{t('importPanel.supportedFormats')}</h3>
        <p className="mt-1 text-xs text-muted-foreground">
          {t('importPanel.supportedFormatsDesc')}
        </p>

        <div className="mt-4 grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
          {supportedFormats.map((format) => (
            <div
              key={format.labelKey}
              className={cn(
                'flex flex-col items-center gap-2 rounded-lg border p-4 text-center transition-colors',
                detectedFormat === format.id
                  ? 'border-primary bg-primary/5'
                  : 'border-border bg-muted/30 hover:bg-muted/50'
              )}
            >
              <format.icon className={cn(
                'h-5 w-5',
                detectedFormat === format.id ? 'text-primary' : 'text-muted-foreground'
              )} />
              <span className="text-xs font-medium text-foreground">{t(format.labelKey)}</span>
              <span className="text-xs text-muted-foreground">{t(format.hintKey)}</span>
            </div>
          ))}
        </div>
      </div>

      {/* Export */}
      <div className="rounded-2xl border border-border bg-card p-6">
        <div className="flex items-center justify-between">
          <div>
            <h3 className="text-sm font-medium text-foreground">{t('importPanel.exportTitle')}</h3>
            <p className="mt-1 text-xs text-muted-foreground">
              {t('importPanel.exportDesc')}
            </p>
          </div>
          <Button
            variant="outline"
            size="sm"
            className="gap-2"
            onClick={async () => {
              try {
                const text = await api.nodes.export({}, 'plain')
                if (!text.trim()) { toast.error(t('importPanel.emptyExport')); return }
                const blob = new Blob([text], { type: 'text/plain' })
                const url = URL.createObjectURL(blob)
                const a = document.createElement('a')
                a.href = url
                a.download = `proxies-${new Date().toISOString().split('T')[0]}.txt`
                a.click()
                URL.revokeObjectURL(url)
                toast.success(t('importPanel.exportedTitle'), { description: t('importPanel.exportedDesc') })
              } catch (err) {
                const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : t('importPanel.exportFailed')
                toast.error(t('importPanel.exportFailed'), { description: msg })
              }
            }}
          >
            <Download className="h-4 w-4" />
            {t('importPanel.exportAll')}
          </Button>
        </div>
      </div>
    </div>
  )
}
