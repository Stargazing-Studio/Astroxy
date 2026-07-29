import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import BarList from '@/components/BarList.vue'
import Sparkline from '@/components/Sparkline.vue'

describe('BarList', () => {
  it('renders bars sorted desc with max width 100%', () => {
    const w = mount(BarList, { props: { data: { US: 5, CN: 10 } } })
    const bars = w.findAll('.h-4 > div')
    expect(bars.length).toBe(2)
    const widths = bars.map((b) => (b.attributes('style') || '').match(/width:\s*([\d.]+)%/)?.[1])
    expect(Number(widths[0])).toBe(100) // CN=10 max
  })

  it('shows empty state when no data', () => {
    const w = mount(BarList, { props: { data: {} } })
    expect(w.text()).toContain('No data')
  })

  it('handles undefined data', () => {
    const w = mount(BarList, { props: {} })
    expect(w.text()).toContain('No data')
  })
})

describe('Sparkline', () => {
  it('renders polyline when values present', () => {
    const w = mount(Sparkline, { props: { values: [1, 2, 3, 4] } })
    expect(w.find('polyline').exists()).toBe(true)
  })
  it('renders fallback text when empty', () => {
    const w = mount(Sparkline, { props: { values: [] } })
    expect(w.find('text').exists()).toBe(true)
  })
})
