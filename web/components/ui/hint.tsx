'use client'

import { ReactElement, ReactNode } from 'react'
import { Tooltip, TooltipContent, TooltipTrigger } from './tooltip'

export function Hint({ content, children }: { content: ReactNode; children: ReactElement }) {
  if (!content) return children
  return <Tooltip delayDuration={350}>
    <TooltipTrigger asChild>{children}</TooltipTrigger>
    <TooltipContent sideOffset={6} className="max-w-xs break-words text-sm">{content}</TooltipContent>
  </Tooltip>
}
