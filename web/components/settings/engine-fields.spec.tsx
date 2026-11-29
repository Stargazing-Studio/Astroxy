import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '@/lib/i18n'
import { EngineFields } from './engine-fields'

afterEach(() => { cleanup(); localStorage.clear() })

it('edits Xray without losing the sing-box path or resource limits', () => {
  localStorage.setItem('ep_locale', 'en')
  const onChange = vi.fn()
  render(<I18nProvider><EngineFields value={{ enabled: true, path: '/opt/sing-box', maxProcesses: 2, batchSize: 64 }} onChange={onChange} /></I18nProvider>)
  fireEvent.change(screen.getByLabelText('Xray path (optional)'), { target: { value: '/opt/xray' } })
  expect(onChange).toHaveBeenCalledWith({ enabled: true, path: '/opt/sing-box', xrayPath: '/opt/xray', maxProcesses: 2, batchSize: 64 })
})
