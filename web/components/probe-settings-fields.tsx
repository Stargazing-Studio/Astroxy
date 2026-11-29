'use client'
import { Disclosure, DisclosureTitle } from '@/components/ui/disclosure'
import { Checkbox } from '@/components/ui/checkbox'
import { ProbeScopeEditor } from './probe-scope-editor'
import { ScenarioEditor } from '@/components/scenario-editor'

import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { useI18n } from '@/lib/i18n'
import { ProbeTargetsEditor } from '@/components/probe-targets-editor'
import type { ProbeDraft } from '@/lib/probe-settings'

export function ProbeSettingsFields({ draft, onChange }: {
  draft: ProbeDraft
  onChange: (patch: Partial<ProbeDraft>) => void
}) {
  const { t } = useI18n()
  return <>
    <ProbeScopeEditor value={draft.scope} onChange={scope => onChange({ scope })} />
    <div className="space-y-2">
      <Label htmlFor="probe-controller">{t('probes.controller')}</Label>
      <Input id="probe-controller" type="url" required value={draft.controller ?? ''}
        onChange={(e) => onChange({ controller: e.target.value })} />
      <p className="text-sm text-muted-foreground">{t('probes.controllerHint')}</p>
    </div>
    <div className="space-y-2">
      <Label htmlFor="probe-source-urls">{t('probes.sourceURLs')}</Label>
      <label className="flex items-center gap-2 text-sm">
        <Checkbox  checked={draft.inheritSource} onCheckedChange={checked => onChange({ inheritSource: (checked === true) })} />
        {t('probes.inheritSource')}
      </label>
      <Textarea id="probe-source-urls" rows={2} disabled={draft.inheritSource} value={draft.sourceText}
        onChange={(e) => onChange({ sourceText: e.target.value })} />
      <p className="text-sm text-muted-foreground">{t('probes.sourceURLsHint')}</p>
    </div>
    <Disclosure className="space-y-4 rounded-lg border p-4">
      <DisclosureTitle className="cursor-pointer font-medium">{t('probes.checkSettings')}</DisclosureTitle>
      <ProbeTargetsEditor value={draft.check_targets ?? []} onChange={(value) => onChange({ check_targets: value })} />
      <label className="flex items-center gap-2 text-sm"><Checkbox  checked={draft.inheritScenarios} onCheckedChange={checked => onChange({ inheritScenarios: (checked === true) })} />{t('scenarios.inherit')}</label>
      {!draft.inheritScenarios && <ScenarioEditor value={draft.scenarios ?? []} onChange={value => onChange({ scenarios: value })} />}
      {!(draft.check_targets?.length) && <div className="space-y-2">
        <Label htmlFor="probe-targets">{t('probes.targets')}</Label>
        <Textarea id="probe-targets" rows={2} value={draft.targetsText}
          onChange={(e) => onChange({ targetsText: e.target.value })} />
        <p className="text-sm text-muted-foreground">{t('probes.targetsHint')}</p>
      </div>}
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
        <Checkbox  checked={draft.inheritEcho} onCheckedChange={checked => onChange({ inheritEcho: (checked === true) })} />
        {t('probes.inheritEcho')}
      </label>
      {!draft.inheritEcho && <div className="space-y-2">
        <Label htmlFor="probe-echo-urls">{t('probes.echoURLs')}</Label>
        <Textarea id="probe-echo-urls" rows={2} value={draft.echoText}
          onChange={(e) => onChange({ echoText: e.target.value })} />
        <p className="text-sm text-muted-foreground">{t('probes.echoURLsHint')}</p>
      </div>}
    </Disclosure>
  </>
}
