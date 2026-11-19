import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { defaultColumns, useNodeView } from './use-node-view'

afterEach(() => { cleanup(); localStorage.clear(); vi.restoreAllMocks() })

it('restores columns and density for the same account without sharing them with another account', () => {
  const { result, rerender } = renderHook(({ name }) => useNodeView(name), { initialProps: { name: 'alice' } })
  expect(result.current.columns).toEqual(defaultColumns)
  act(() => result.current.setColumn('source', true))
  act(() => result.current.setCompact(true))
  rerender({ name: 'bob' })
  expect(result.current.compact).toBe(false)
  expect(result.current.columns.source).toBe(false)
  rerender({ name: 'alice' })
  expect(result.current.compact).toBe(true)
  expect(result.current.columns.source).toBe(true)
  act(() => result.current.reset())
  expect(result.current.compact).toBe(false)
  expect(result.current.columns).toEqual(defaultColumns)
})

it('ignores corrupt preferences and keeps the proxy name visible', () => {
  localStorage.setItem('astroxy:node-view:alice', '{invalid')
  const { result, unmount } = renderHook(() => useNodeView('alice'))
  expect(result.current.columns).toEqual(defaultColumns)
  unmount()
  localStorage.setItem('astroxy:node-view:alice', JSON.stringify({ columns: { name: false, source: true, status: 'hidden' }, compact: 'yes' }))
  const next = renderHook(() => useNodeView('alice'))
  expect(next.result.current.columns.name).toBe(true)
  expect(next.result.current.columns.source).toBe(true)
  expect(next.result.current.columns.status).toBe(true)
  expect(next.result.current.compact).toBe(false)
})

it('keeps the table usable when storage is unavailable', () => {
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('denied') })
  const { result } = renderHook(() => useNodeView('alice'))
  act(() => result.current.setCompact(true))
  expect(result.current.compact).toBe(true)
})
