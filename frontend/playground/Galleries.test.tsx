import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it } from 'vitest'
import { NavigationGallery } from './Galleries'

it('updates connection details without persisting sidebar state', async () => {
  const user = userEvent.setup()
  const cookies = document.cookie
  render(<NavigationGallery />)
  await user.click(screen.getByRole('button', { name: /orders-sandbox/ }))
  expect(screen.getByText('sandbox.internal')).toBeTruthy()
  await user.keyboard('{Control>}b{/Control}')
  expect(document.cookie).toBe(cookies)
})
