import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'
import { I18nProvider } from '@/lib/i18n'
import { NodeCapabilities } from './node-capabilities'

afterEach(cleanup)
it('distinguishes checking, forwarding, export support and TLS permission', () => {
  localStorage.setItem('ep_locale', 'en')
  render(<I18nProvider><NodeCapabilities value={{ probe: { supported: true }, forward: { supported: false, reason: 'probe_only' }, exports: { clash: { supported: true }, surge: { supported: false } }, insecureTLS: true }} /></I18nProvider>)
  expect(screen.getByText('Local checking is supported; built-in forwarding is not.')).toBeTruthy()
  expect(screen.getByText('Not supported by this exporter.')).toBeTruthy()
  expect(screen.getByText(/skips certificate verification/)).toBeTruthy()
})
