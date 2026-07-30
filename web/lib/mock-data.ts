// Re-export shared type definitions and formatting helpers.
// Mock data arrays have been removed — the UI now fetches from the real
// backend (see lib/api.ts). This file is kept only so existing imports
// (`import { ... } from '@/lib/mock-data'`) keep working during the
// transition and components that need type-only imports have a stable path.
//
// New code should import directly from `@/lib/types` and `@/lib/format`.

export * from '@/lib/types'
export { formatBytes, formatSpeed, formatRelativeTime } from '@/lib/format'
