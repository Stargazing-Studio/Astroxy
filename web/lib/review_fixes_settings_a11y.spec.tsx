import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import { I18nProvider } from '@/lib/i18n'
import { SettingRow } from '@/app/(protected)/settings/page'
import { Input } from '@/components/ui/input'
import { Slider } from '@/components/ui/slider'

afterEach(() => {
  cleanup()
  // ResizeObserver stub stays installed (stubGlobal is re-applied per file).
  localStorage.clear()
})

// Radix's use-size hook (used by Slider) needs ResizeObserver, which jsdom lacks.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
vi.stubGlobal('ResizeObserver', ResizeObserverStub)

// R35: every settings control must expose the field's visible label as its
// accessible name. Radix puts role="slider" on the Thumb, not the Root, so the
// name has to reach the thumb via aria-labelledby.
it('review: slider settings control exposes the field label as its accessible name', () => {
  render(
    <I18nProvider>
      <SettingRow label="Max retries" description="Retries before giving up">
        <div className="flex items-center gap-4">
          <Slider value={[3]} min={0} max={10} step={1} />
          <span>3</span>
        </div>
      </SettingRow>
    </I18nProvider>,
  )
  const slider = screen.getByRole('slider', { name: 'Max retries' })
  expect(slider).toBeTruthy()
  expect(slider.getAttribute('aria-labelledby')).toBeTruthy()
})

it('review: input settings control exposes the field label as its accessible name', () => {
  render(
    <I18nProvider>
      <SettingRow label="HTTP port" description="Listener port">
        <Input value="8080" onChange={() => {}} />
      </SettingRow>
    </I18nProvider>,
  )
  expect(screen.getByRole('textbox', { name: 'HTTP port' })).toBeTruthy()
})

it('review: slider description is associated as the accessible description', () => {
  render(
    <I18nProvider>
      <SettingRow label="Retry delay" description="Delay between retries">
        <Slider value={[1000]} min={100} max={5000} step={100} />
      </SettingRow>
    </I18nProvider>,
  )
  const slider = screen.getByRole('slider', { name: 'Retry delay' })
  const describedBy = slider.getAttribute('aria-describedby')
  expect(describedBy).toBeTruthy()
  expect(document.getElementById(describedBy as string)?.textContent).toContain('Delay between retries')
})
