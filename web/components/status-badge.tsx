'use client'

import { cn } from '@/lib/utils'
import type { NodeStatus } from '@/lib/types'
import { useI18n } from '@/lib/i18n'

interface StatusBadgeProps {
  status: NodeStatus
  showLabel?: boolean
  size?: 'sm' | 'md'
}

const statusConfig: Record<NodeStatus, { labelKey: string; className: string; dotClass: string }> = {
  healthy: {
    labelKey: 'status.healthy',
    className: 'bg-status-healthy/10 text-status-healthy border-status-healthy/20',
    dotClass: 'bg-status-healthy',
  },
  pending: {
    labelKey: 'status.pending',
    className: 'bg-status-pending/10 text-status-pending border-status-pending/20',
    dotClass: 'bg-status-pending',
  },
  unavailable: {
    labelKey: 'status.unavailable',
    className: 'bg-status-unavailable/10 text-status-unavailable border-status-unavailable/20',
    dotClass: 'bg-status-unavailable',
  },
  blacklisted: {
    labelKey: 'status.blacklisted',
    className: 'bg-status-blacklisted/10 text-status-blacklisted border-status-blacklisted/20',
    dotClass: 'bg-status-blacklisted',
  },
  disabled: {
    labelKey: 'status.disabled',
    className: 'bg-status-disabled/10 text-status-disabled border-status-disabled/20',
    dotClass: 'bg-status-disabled',
  },
}

export function StatusBadge({ status, showLabel = true, size = 'md' }: StatusBadgeProps) {
  const { t } = useI18n()
  const config = statusConfig[status]

  return (
    <span
      className={cn(
        'inline-flex items-center gap-1.5 rounded-full border font-medium',
        config.className,
        size === 'sm' ? 'px-2 py-0.5 text-xs' : 'px-2.5 py-1 text-xs'
      )}
    >
      <span
        className={cn(
          'rounded-full',
          config.dotClass,
          size === 'sm' ? 'h-1.5 w-1.5' : 'h-2 w-2',
        )}
      />
      {showLabel && t(config.labelKey)}
    </span>
  )
}

export function StatusDot({ status }: { status: NodeStatus }) {
  const config = statusConfig[status]
  
  return (
    <span
      className={cn(
        'h-2 w-2 rounded-full',
        config.dotClass,
      )}
    />
  )
}
