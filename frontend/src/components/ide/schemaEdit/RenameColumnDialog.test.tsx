import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { RenameColumnDialog } from './RenameColumnDialog'

/** Waits for the dialog to preselect the name shortly after it opens; typing before that is overwritten. */
async function findPreselectedInput() {
  const input = screen.getByLabelText<HTMLInputElement>(/new name for orders\.status/i)
  await waitFor(() => {
    expect(input).toHaveFocus()
    expect([input.selectionStart, input.selectionEnd]).toEqual([0, 'status'.length])
  })
  return input
}

describe('RenameColumnDialog', () => {
  it('preselects the current name for quick overtyping', () => {
    render(
      <RenameColumnDialog
        open
        onOpenChange={vi.fn()}
        tableName="orders"
        columnName="status"
        pending={false}
        onSubmit={vi.fn()}
      />,
    )
    expect(screen.getByLabelText(/new name for orders\.status/i)).toHaveValue('status')
  })

  it('rejects an empty name and the unchanged name', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn()
    render(
      <RenameColumnDialog
        open
        onOpenChange={vi.fn()}
        tableName="orders"
        columnName="status"
        pending={false}
        onSubmit={onSubmit}
      />,
    )
    const input = await findPreselectedInput()
    await user.clear(input)
    expect(screen.getByRole('button', { name: /^rename$/i })).toBeDisabled()

    await user.type(input, 'status')
    expect(screen.getByText('Enter a different name.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^rename$/i })).toBeDisabled()

    await user.clear(input)
    await user.type(input, 'order_status')
    await user.click(screen.getByRole('button', { name: /^rename$/i }))
    expect(onSubmit).toHaveBeenCalledWith('order_status')
  })

  it('submits the trimmed new name', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn()
    render(
      <RenameColumnDialog
        open
        onOpenChange={vi.fn()}
        tableName="orders"
        columnName="status"
        pending={false}
        onSubmit={onSubmit}
      />,
    )
    const input = await findPreselectedInput()
    await user.clear(input)
    await user.type(input, '  order_status  ')
    await user.click(screen.getByRole('button', { name: /^rename$/i }))
    expect(onSubmit).toHaveBeenCalledWith('order_status')
  })

  it('disables Cancel and Submit while pending', () => {
    render(
      <RenameColumnDialog
        open
        onOpenChange={vi.fn()}
        tableName="orders"
        columnName="status"
        pending
        onSubmit={vi.fn()}
      />,
    )
    expect(screen.getByRole('button', { name: /cancel/i })).toBeDisabled()
    expect(screen.getByRole('button', { name: /renaming/i })).toBeDisabled()
  })
})
