'use client'

import { useState } from 'react'
import { useRouter } from 'next/navigation'
import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import { Progress } from '@/components/ui/progress'
import { cn } from '@/lib/utils'
import { toast } from 'sonner'
import { api, ApiError } from '@/lib/api'
import { ImportParseResult, ImportResult } from '@/lib/types'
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
  { icon: FileText, label: 'Raw URI List', hint: 'One URI per line', id: 'raw' },
  { icon: FileCode, label: 'Base64', hint: 'Encoded subscription', id: 'base64' },
  { icon: FileText, label: 'Clash YAML', hint: 'Clash proxy config', id: 'clash' },
  { icon: FileJson, label: 'JSON', hint: 'Array of proxies', id: 'json' },
  { icon: FileSpreadsheet, label: 'CSV', hint: 'Comma-separated', id: 'csv' },
]

interface ParsedResult {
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
}

export function ImportPanel() {
  const router = useRouter()
  const [content, setContent] = useState('')
  const [isImporting, setIsImporting] = useState(false)
  const [isParsing, setIsParsing] = useState(false)
  const [parseProgress, setParseProgress] = useState(0)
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

  const handleParse = async () => {
    if (!content.trim()) return

    setIsParsing(true)
    setParsedResult(null)
    setImportResult(null)
    setParseProgress(0)

    const interval = setInterval(() => {
      setParseProgress((prev) => Math.min(prev + 10, 90))
    }, 100)

    try {
      const res: ImportParseResult = await api.importer.parse(content, detectedFormat || undefined)
      setParsedResult({
        detectedFormat: res.detectedFormat,
        valid: res.valid,
        invalid: res.invalid,
        duplicate: res.duplicate,
        errors: res.errors || [],
      })
      // Update detected format from the server's detection.
      if (res.detectedFormat) setDetectedFormat(res.detectedFormat)
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Parse failed'
      toast.error('Parse failed', { description: msg })
    } finally {
      clearInterval(interval)
      setParseProgress(100)
      setIsParsing(false)
    }
  }

  const handleImport = async () => {
    if (!parsedResult) return

    setIsImporting(true)

    try {
      const res: ImportResult = await api.importer.import(content, detectedFormat || undefined)
      setImportResult({
        success: true,
        message: 'Import completed successfully',
        parsed: parsedResult,
        imported: res.imported,
      })

      toast.success('Import completed', {
        description: `${res.imported} nodes have been imported`,
      })
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Import failed'
      setImportResult({
        success: false,
        message: msg,
        imported: 0,
      })
      toast.error('Import failed', { description: msg })
    } finally {
      setIsImporting(false)
    }
  }

  const handleReset = () => {
    setContent('')
    setParsedResult(null)
    setImportResult(null)
    setDetectedFormat(null)
  }

  return (
    <div className="space-y-6">
      {/* Import area */}
      <div className="rounded-2xl border border-border bg-card p-6">
        <h3 className="text-sm font-medium text-foreground">Import Nodes</h3>
        <p className="mt-1 text-xs text-muted-foreground">
          Paste your proxy configuration in any supported format
        </p>

        <Textarea
          value={content}
          onChange={(e) => {
            setContent(e.target.value)
            detectFormat(e.target.value)
            setParsedResult(null)
            setImportResult(null)
          }}
          placeholder="Paste your proxy URIs, subscription content, or configuration here..."
          className="mt-4 h-[200px] resize-none font-mono text-xs"
          disabled={isImporting}
        />

        <div className="mt-4 flex items-center justify-between">
          <div className="flex items-center gap-4">
            <span className="text-xs text-muted-foreground">
              {content.trim().split('\n').filter(l => l.trim()).length} lines
            </span>
            {detectedFormat && (
              <span className="flex items-center gap-1.5 text-xs text-primary">
                <Check className="h-3 w-3" />
                Detected: {supportedFormats.find(f => f.id === detectedFormat)?.label || 'Unknown'}
              </span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={handleReset}
              disabled={!content || isImporting || isParsing}
            >
              Clear
            </Button>
            {!parsedResult ? (
              <Button
                size="sm"
                onClick={handleParse}
                disabled={!content.trim() || isParsing}
                className="gap-2"
              >
                {isParsing ? (
                  <>
                    <Loader2 className="h-4 w-4 animate-spin" />
                    Parsing...
                  </>
                ) : (
                  'Parse'
                )}
              </Button>
            ) : (
              <Button
                size="sm"
                onClick={handleImport}
                disabled={isImporting || parsedResult.valid === 0}
                className="gap-2"
              >
                {isImporting ? (
                  <>
                    <Loader2 className="h-4 w-4 animate-spin" />
                    Importing...
                  </>
                ) : (
                  <>
                    <Upload className="h-4 w-4" />
                    Import {parsedResult.valid} Nodes
                  </>
                )}
              </Button>
            )}
          </div>
        </div>

        {/* Parse progress */}
        {isParsing && (
          <div className="mt-4 animate-fade-in">
            <Progress value={parseProgress} className="h-1" />
            <p className="mt-1 text-xs text-muted-foreground text-center">
              Parsing content... {parseProgress}%
            </p>
          </div>
        )}

        {/* Parse results */}
        {parsedResult && !importResult && (
          <div className="mt-4 space-y-4 animate-fade-in">
            <div className="grid grid-cols-3 gap-4">
              <div className="rounded-lg border border-status-healthy/20 bg-status-healthy/5 p-3">
                <div className="flex items-center gap-2">
                  <CheckCircle className="h-4 w-4 text-status-healthy" />
                  <span className="text-xs text-muted-foreground">Valid</span>
                </div>
                <p className="mt-1 text-lg font-semibold text-status-healthy">
                  {parsedResult.valid}
                </p>
              </div>
              <div className="rounded-lg border border-status-unavailable/20 bg-status-unavailable/5 p-3">
                <div className="flex items-center gap-2">
                  <XCircle className="h-4 w-4 text-status-unavailable" />
                  <span className="text-xs text-muted-foreground">Invalid</span>
                </div>
                <p className="mt-1 text-lg font-semibold text-status-unavailable">
                  {parsedResult.invalid}
                </p>
              </div>
              <div className="rounded-lg border border-status-pending/20 bg-status-pending/5 p-3">
                <div className="flex items-center gap-2">
                  <AlertCircle className="h-4 w-4 text-status-pending" />
                  <span className="text-xs text-muted-foreground">Duplicate</span>
                </div>
                <p className="mt-1 text-lg font-semibold text-status-pending">
                  {parsedResult.duplicate}
                </p>
              </div>
            </div>

            {/* Error details */}
            {parsedResult.errors.length > 0 && (
              <div className="rounded-lg border border-status-unavailable/20 bg-status-unavailable/5 p-4">
                <p className="text-sm font-medium text-status-unavailable mb-2">
                  Invalid entries ({parsedResult.errors.length})
                </p>
                <div className="space-y-2 max-h-[120px] overflow-y-auto">
                  {parsedResult.errors.map((error, i) => (
                    <div key={i} className="text-xs">
                      <span className="text-muted-foreground">Line {error.line}:</span>{' '}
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
                <p className="mt-1 text-xs text-muted-foreground">
                  {importResult.imported} nodes have been added to your pool
                </p>
                <div className="mt-3 flex items-center gap-2">
                  <Button size="sm" variant="outline" onClick={handleReset}>
                    Import More
                  </Button>
                  <Button size="sm" onClick={() => router.push('/nodes')} className="gap-2">
                    Go to Nodes
                    <ArrowRight className="h-3 w-3" />
                  </Button>
                </div>
              </div>
            </div>
          </div>
        )}
      </div>

      {/* Supported formats */}
      <div className="rounded-2xl border border-border bg-card p-6">
        <h3 className="text-sm font-medium text-foreground">Supported Formats</h3>
        <p className="mt-1 text-xs text-muted-foreground">
          The importer will auto-detect the format
        </p>

        <div className="mt-4 grid grid-cols-5 gap-3">
          {supportedFormats.map((format) => (
            <div
              key={format.label}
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
              <span className="text-xs font-medium text-foreground">{format.label}</span>
              <span className="text-[10px] text-muted-foreground">{format.hint}</span>
            </div>
          ))}
        </div>
      </div>

      {/* Export */}
      <div className="rounded-2xl border border-border bg-card p-6">
        <div className="flex items-center justify-between">
          <div>
            <h3 className="text-sm font-medium text-foreground">Export Nodes</h3>
            <p className="mt-1 text-xs text-muted-foreground">
              Download your current node configuration
            </p>
          </div>
          <Button
            variant="outline"
            size="sm"
            className="gap-2"
            onClick={async () => {
              try {
                const text = await api.sub.download({ format: 'plain' })
                const blob = new Blob([text], { type: 'text/plain' })
                const url = URL.createObjectURL(blob)
                const a = document.createElement('a')
                a.href = url
                a.download = `proxies-${new Date().toISOString().split('T')[0]}.txt`
                a.click()
                URL.revokeObjectURL(url)
                toast.success('Nodes exported', { description: 'Plain URI list downloaded' })
              } catch (err) {
                const msg = err instanceof ApiError ? err.message : err instanceof Error ? err.message : 'Export failed'
                toast.error('Export failed', { description: msg })
              }
            }}
          >
            <Download className="h-4 w-4" />
            Export All Nodes
          </Button>
        </div>
      </div>
    </div>
  )
}
