import { fireEvent, screen, waitFor } from '@testing-library/react'

export async function selectChoice(control: HTMLElement, value: string) {
  await waitFor(() => { if (control.hasAttribute('disabled')) throw new Error('Selection is not ready') })
  fireEvent.keyDown(control, { key: 'ArrowDown' })
  const list = await screen.findByRole('listbox')
  const option = await waitFor(() => {
    const item = [...list.querySelectorAll<HTMLElement>('[role="option"]')].find(item => item.dataset.value === value)
    if (!item) throw new Error(`Missing choice: ${value}`)
    return item
  })
  fireEvent.click(option)
}
