import { fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it } from 'vitest'
import Playground from './Playground'

it('keeps live appearance settings across galleries and restores the SQLWarden defaults', async () => {
  const user = userEvent.setup()
  render(<Playground />)
  const controls = within(screen.getByRole('complementary', { name: 'Appearance' }))
  const root = document.documentElement
  const radius = controls.getByRole('slider', { name: 'Corner radius' })
  fireEvent.change(radius, { target: { value: '0.75' } })
  await user.click(controls.getByRole('button', { name: /dark/i }))
  await user.click(controls.getByRole('button', { name: 'Indigo' }))
  await user.click(controls.getByRole('combobox', { name: 'Surface' }))
  await user.click(await screen.findByRole('option', { name: 'Warm' }))
  expect(root.style.getPropertyValue('--sidebar')).not.toBe('')
  const gallery = screen.getByRole('tab', { name: 'Controls' })
  await user.click(gallery)
  expect(gallery).toHaveAttribute('aria-selected', 'true')
  expect(root.style.getPropertyValue('--radius')).toBe('0.75rem')
  expect(root.style.getPropertyValue('--primary')).not.toBe('')
  expect(root).toHaveClass('dark')
  await user.click(controls.getByRole('button', { name: 'Reset' }))
  expect(root.style.getPropertyValue('--radius')).toBe('')
  expect(root.style.getPropertyValue('--primary')).toBe('')
  expect(root).toHaveClass('light')
})
