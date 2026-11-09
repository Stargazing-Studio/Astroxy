import type { ReactNode } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { toast } from 'sonner'
import RootLayout from '@/app/layout'

vi.mock('next/font/google', () => ({ Inter: () => ({ variable: 'inter' }), JetBrains_Mono: () => ({ variable: 'mono' }) }))
vi.mock('@vercel/analytics/next', () => ({ Analytics: () => null }))
vi.mock('@/lib/auth-context', () => ({ AuthProvider: ({ children }: { children: ReactNode }) => children }))

beforeEach(() => {
  vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() })))
})
afterEach(() => { cleanup(); toast.dismiss(); vi.unstubAllGlobals() })

it('renders operation errors from the shared root notification outlet', async () => {
  const root = RootLayout({ children: <button onClick={() => toast.error('Subscription download failed', { description: 'subscription token required', duration: Infinity })}>Download</button> })
  render(root.props.children.props.children)
  fireEvent.click(screen.getByRole('button', { name: 'Download' }))
  expect(await screen.findByText('Subscription download failed')).toBeTruthy()
  expect(screen.getByText('subscription token required')).toBeTruthy()
})
