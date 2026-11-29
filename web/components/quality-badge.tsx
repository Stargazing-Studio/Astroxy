'use client'

import { Hint } from '@/components/ui/hint'
import { cn } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'

// IP-quality type → tailwind classes (bg/text/border). Each type gets a stable,
// distinct hue consistent with the rest of the UI: residential is healthy-green,
// datacenter is neutral/pending, vpn/tor escalate toward unavailable/red.
const typeConfig: Record<string, { className: string; dotClass: string }> = {
  residential: {
    className: 'bg-status-healthy/10 text-status-healthy border-status-healthy/20',
    dotClass: 'bg-status-healthy',
  },
  datacenter: {
    className: 'bg-status-pending/10 text-status-pending border-status-pending/20',
    dotClass: 'bg-status-pending',
  },
  proxy: {
    className: 'bg-amber-500/10 text-amber-600 dark:text-amber-400 border-amber-500/20',
    dotClass: 'bg-amber-500',
  },
  vpn: {
    className: 'bg-orange-500/10 text-orange-600 dark:text-orange-400 border-orange-500/20',
    dotClass: 'bg-orange-500',
  },
  tor: {
    className: 'bg-status-unavailable/10 text-status-unavailable border-status-unavailable/20',
    dotClass: 'bg-status-unavailable',
  },
  unknown: {
    className: 'bg-muted text-muted-foreground border-border',
    dotClass: 'bg-muted-foreground',
  },
}

interface QualityBadgeProps {
  /** 0-100 quality score (100 = residential). 0 means "not evaluated". */
  score?: number
  /** residential | datacenter | vpn | tor | proxy | unknown */
  type?: string
  status?: string
  /** Show the numeric score alongside the type label. Default true. */
  showScore?: boolean
  size?: 'sm' | 'md'
}

// QualityBadge renders a node's exit-IP quality as a colored pill: a dot keyed
// off the type label + the localized type name + (optionally) the numeric score.
// When no evaluation ran (score 0, empty type) it renders a muted "—" so the
// column stays visually consistent rather than empty.
export function QualityBadge({ score, type, status, showScore = true, size = 'sm' }: QualityBadgeProps) {
  const { t } = useI18n()
  const label = type && typeConfig[type] ? type : 'unknown'
  const cfg = typeConfig[label]
  const evaluated = (score ?? 0) > 0 || (!!type && type !== 'unknown')
  const reason = status && ['no_exit_ip', 'database_unavailable', 'unknown'].includes(status) ? status : null

  if (!evaluated) {
    return (
      <Hint content={reason ? t(`quality.status.${reason}Hint`) : t('quality.notEvaluatedHint')}><span tabIndex={0}
        className={cn(
          'inline-flex items-center gap-1 rounded-md border px-1.5 font-mono text-[10px] font-semibold',
          size === 'sm' ? 'h-5 min-w-[1.75rem]' : 'h-6 min-w-[2rem] px-2 text-xs',
          cfg.className,
        )}

      >
        {reason ? t(`quality.status.${reason}`) : '—'}
      </span></Hint>
    )
  }

  return (
    <Hint content={t('quality.hint', { score: score ?? 0, type: label })}><span tabIndex={0}

      className={cn(
        'inline-flex items-center gap-1 rounded-md border px-1.5 font-mono text-[10px] font-semibold',
        size === 'sm' ? 'h-5 min-w-[1.75rem]' : 'h-6 min-w-[2rem] px-2 text-xs',
        cfg.className,
      )}
    >
      <span className={cn('h-1.5 w-1.5 rounded-full', cfg.dotClass)} />
      <span>{t(`quality.type.${label}`)}</span>
      {showScore && (score ?? 0) > 0 && <span className="opacity-70">{score}</span>}
    </span></Hint>
  )
}
