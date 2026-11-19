'use client'

import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { useI18n } from '@/lib/i18n'
import type { ProbeDraft } from '@/lib/probe-settings'

export function ProbeSettingsFields({ draft, onChange }: {
  draft: ProbeDraft
  onChange: (patch: Partial<ProbeDraft>) => void
}) {
  const { t } = useI18n()
  return <>
    <div className="space-y-2">
      <Label htmlFor="probe-controller">{t('probes.controller')}</Label>
      <Input id="probe-controller" type="url" required value={draft.controller ?? ''}
        onChange={(e) => onChange({ controller: e.target.value })} />
      <p className="text-sm text-muted-foreground">{t('probes.controllerHint')}</p>
    </div>
    <div className="space-y-2">
      <Label htmlFor="probe-source-urls">{t('probes.sourceURLs')}</Label>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={draft.inheritSource} onChange={(e) => onChange({ inheritSource: e.target.checked })} />
        {t('probes.inheritSource')}
      </label>
      <Textarea id="probe-source-urls" rows={2} disabled={draft.inheritSource} value={draft.sourceText}
        onChange={(e) => onChange({ sourceText: e.target.value })} />
      <p className="text-sm text-muted-foreground">{t('probes.sourceURLsHint')}</p>
    </div>
    <details className="space-y-4 rounded-lg border p-4">
      <summary className="cursor-pointer font-medium">{t('probes.checkSettings')}</summary>
      <div className="space-y-2">
        <Label htmlFor="probe-targets">{t('probes.targets')}</Label>
        <Textarea id="probe-targets" rows={2} value={draft.targetsText}
          onChange={(e) => onChange({ targetsText: e.target.value })} />
        <p className="text-sm text-muted-foreground">{t('probes.targetsHint')}</p>
      </div>
      <div className="grid grid-cols-2 gap-4">
        <div className="space-y-2">
          <Label htmlFor="probe-timeout">{t('probes.timeout')}</Label>
          <Input id="probe-timeout" type="number" required min={0} max={30} step={1}
            value={draft.timeout_s ?? 0} onChange={(e) => onChange({ timeout_s: e.target.value })} />
        </div>
        <div className="space-y-2">
          <Label htmlFor="probe-concurrency">{t('probes.concurrency')}</Label>
          <Input id="probe-concurrency" type="number" required min={0} max={8} step={1}
            value={draft.concurrency ?? 0} onChange={(e) => onChange({ concurrency: e.target.value })} />
        </div>
      </div>
      <p className="text-sm text-muted-foreground">{t('probes.limitsHint')}</p>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={draft.inheritEcho} onChange={(e) => onChange({ inheritEcho: e.target.checked })} />
        {t('probes.inheritEcho')}
      </label>
      {!draft.inheritEcho && <div className="space-y-2">
        <Label htmlFor="probe-echo-urls">{t('probes.echoURLs')}</Label>
        <Textarea id="probe-echo-urls" rows={2} value={draft.echoText}
          onChange={(e) => onChange({ echoText: e.target.value })} />
        <p className="text-sm text-muted-foreground">{t('probes.echoURLsHint')}</p>
      </div>}
    </details>
  </>
}
