'use client'

import Link from 'next/link'
import { cn } from '@/lib/utils'
import { LucideIcon } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

interface KPICardProps {
  title: string
  value: string | number
  subtitle?: string
  icon: LucideIcon
  trend?: {
    value: number
    isPositive: boolean
  }
  variant?: 'default' | 'healthy' | 'warning' | 'danger' | 'info'
  href?: string
}

const variantStyles = {
  default: {
    icon: 'text-muted-foreground',
  },
  healthy: {
    icon: 'text-status-healthy',
  },
  warning: {
    icon: 'text-status-pending',
  },
  danger: {
    icon: 'text-status-unavailable',
  },
  info: {
    icon: 'text-primary',
  },
}

export function KPICard({
  title,
  value,
  subtitle,
  icon: Icon,
  trend,
  variant = 'default',
  href,
}: KPICardProps) {
  const { t } = useI18n()
  const styles = variantStyles[variant]

  const content = (
    <>
      {/* Top row: title + icon */}
      <div className="flex items-start justify-between gap-2">
        <p className="text-sm text-muted-foreground">{title}</p>
        <div
          className={cn(
            'flex h-5 w-5 shrink-0 items-center justify-center'
          )}
        >
          <Icon className={cn('h-4 w-4', styles.icon)} />
        </div>
      </div>
      
      {/* Bottom row: value + subtitle/trend */}
      <div className="mt-3">
        <p className="text-2xl font-semibold tracking-tight tabular-nums text-foreground break-words">
          {value}
        </p>
        {subtitle && (
          <p className="text-xs text-muted-foreground truncate">{subtitle}</p>
        )}
        {trend && (
          <p className="text-xs">
            <span
              className={cn(
                'font-medium',
                trend.isPositive ? 'text-status-healthy' : 'text-status-unavailable'
              )}
            >
              {trend.isPositive ? '+' : ''}{trend.value}%
            </span>
            <span className="text-muted-foreground ml-1">{t('kpi.vsLast')}</span>
          </p>
        )}
      </div>
      
    </>
  )
  const className = 'group block h-full min-h-[112px] rounded-lg p-4 transition-colors hover:bg-muted/60 focus-visible:outline-2 focus-visible:outline-primary'
  return href ? <Link href={href} className={className}>{content}</Link> : <div className={className}>{content}</div>
}
