import type { ReactNode } from 'react'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import DashboardPage from './page'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'

vi.mock('@/components/app-shell', () => ({ AppShell: ({ children }: { children: ReactNode }) => <main>{children}</main> }))
vi.mock('@/components/dashboard/kpi-card', () => ({ KPICard: ({ title, value }: { title: string; value: ReactNode }) => <div aria-label={title}>{value}</div> }))
vi.mock('@/components/dashboard/quick-actions', () => ({ QuickActions: () => null }))
vi.mock('@/components/dashboard/traffic-chart', () => ({ TrafficChart: () => <div>Traffic chart</div> }))
vi.mock('@/components/dashboard/health-donut', () => ({ HealthDonut: () => <div>Health chart</div> }))
vi.mock('@/components/dashboard/regional-chart', () => ({ RegionalChart: () => <div>Regions chart</div> }))
vi.mock('@/components/dashboard/recent-events', () => ({ RecentEvents: () => <div>Events list</div> }))
vi.mock('@/components/dashboard/source-summary', () => ({ SourceSummary: () => <div>Source list</div> }))
vi.mock('@/hooks/use-traffic-speed', () => ({ useTrafficSpeed: () => ({}) }))
vi.mock('@/lib/api', () => ({ api: {
  stats: { get: vi.fn() }, events: { list: vi.fn() }, traffic: { list: vi.fn() }, sources: { list: vi.fn() },
  groups: { byRegion: vi.fn() }, system: { health: vi.fn() }, distribute: { stats: vi.fn() },
} }))

beforeEach(() => {
  vi.resetAllMocks()
  localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.events.list).mockResolvedValue([])
  vi.mocked(api.traffic.list).mockResolvedValue([])
  vi.mocked(api.sources.list).mockResolvedValue([])
  vi.mocked(api.groups.byRegion).mockResolvedValue([])
  vi.mocked(api.system.health).mockResolvedValue({ mode: 'proxy' } as never)
})
afterEach(() => { cleanup(); localStorage.clear() })

it('shows unknown counts after an initial failure and real zero after recovery', async () => {
  vi.mocked(api.stats.get).mockRejectedValue(new Error('stats offline'))
  render(<I18nProvider><DashboardPage /></I18nProvider>)
  await screen.findByRole('alert')
  expect(screen.getByLabelText('Total Nodes').textContent).toBe('—')
  expect(screen.queryByText('Health chart')).toBeNull()
  expect(api.distribute.stats).not.toHaveBeenCalled()
  vi.mocked(api.stats.get).mockResolvedValue({ totalNodes: 0, healthyNodes: 0, pendingNodes: 0, blacklistedNodes: 0, totalUpload: 0, totalDownload: 0 } as never)
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() => expect(screen.getByLabelText('Total Nodes').textContent).toBe('0'))
  expect(screen.queryByRole('alert')).toBeNull()
})

it('preserves previously loaded counts after a failed refresh', async () => {
  vi.mocked(api.stats.get).mockResolvedValue({ totalNodes: 12, healthyNodes: 9, totalUpload: 0, totalDownload: 0 } as never)
  render(<I18nProvider><DashboardPage /></I18nProvider>)
  await waitFor(() => expect(screen.getByLabelText('Total Nodes').textContent).toBe('12'))
  vi.mocked(api.stats.get).mockRejectedValue(new Error('stats offline'))
  await act(async () => { window.dispatchEvent(new Event('app:refresh')) })
  expect((await screen.findByRole('alert')).textContent).toContain('Showing data from')
  expect(screen.getByLabelText('Total Nodes').textContent).toBe('12')
})
