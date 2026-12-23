import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { TransactionGuardDialog } from './TransactionGuardDialog'

describe('TransactionGuardDialog', () => {
  it('renders switch-to-auto copy with the pending statement count', () => {
    render(
      <TransactionGuardDialog
        open
        reason="switch-to-auto"
        pendingStatements={1}
        onCommit={vi.fn()}
        onRollback={vi.fn()}
        onOpenChange={vi.fn()}
      />,
    )
    const dialog = screen.getByRole('alertdialog')
    expect(dialog).toHaveTextContent(/switching to auto-commit/i)
    expect(dialog).toHaveTextContent('1 statement pending.')
  })

  it('renders close-connection copy with the pending statement count', () => {
    render(
      <TransactionGuardDialog
        open
        reason="close-connection"
        pendingStatements={3}
        onCommit={vi.fn()}
        onRollback={vi.fn()}
        onOpenChange={vi.fn()}
      />,
    )
    const dialog = screen.getByRole('alertdialog')
    expect(dialog).toHaveTextContent(/closing without resolving it/i)
    expect(dialog).toHaveTextContent('3 statements pending.')
  })

  it('calls onCommit when Commit is clicked', async () => {
    const user = userEvent.setup()
    const onCommit = vi.fn()
    render(
      <TransactionGuardDialog
        open
        reason="switch-to-auto"
        pendingStatements={2}
        onCommit={onCommit}
        onRollback={vi.fn()}
        onOpenChange={vi.fn()}
      />,
    )
    await user.click(screen.getByRole('button', { name: /^commit$/i }))
    expect(onCommit).toHaveBeenCalled()
  })

  it('calls onRollback when Roll back is clicked', async () => {
    const user = userEvent.setup()
    const onRollback = vi.fn()
    render(
      <TransactionGuardDialog
        open
        reason="switch-to-auto"
        pendingStatements={2}
        onCommit={vi.fn()}
        onRollback={onRollback}
        onOpenChange={vi.fn()}
      />,
    )
    await user.click(screen.getByRole('button', { name: /^roll back$/i }))
    expect(onRollback).toHaveBeenCalled()
  })

  it('calls onOpenChange(false) when Cancel is clicked, without calling onCommit or onRollback', async () => {
    const user = userEvent.setup()
    const onOpenChange = vi.fn()
    const onCommit = vi.fn()
    const onRollback = vi.fn()
    render(
      <TransactionGuardDialog
        open
        reason="switch-to-auto"
        pendingStatements={2}
        onCommit={onCommit}
        onRollback={onRollback}
        onOpenChange={onOpenChange}
      />,
    )
    await user.click(screen.getByRole('button', { name: /cancel/i }))
    expect(onOpenChange).toHaveBeenCalledWith(false, expect.anything())
    expect(onCommit).not.toHaveBeenCalled()
    expect(onRollback).not.toHaveBeenCalled()
  })

  it('names the connection whose last tab closes', () => {
    render(
      <TransactionGuardDialog
        open
        reason="close-tab"
        connectionName="Billing primary"
        pendingStatements={1}
        onCommit={vi.fn()}
        onRollback={vi.fn()}
        onOpenChange={vi.fn()}
      />,
    )
    expect(screen.getByRole('alertdialog')).toHaveTextContent(/last editor tab on Billing primary/)
  })

  it('stays open while the commit runs, and Cancel then cancels the commit', async () => {
    const user = userEvent.setup()
    const onOpenChange = vi.fn()
    const onCancelPending = vi.fn()
    render(
      <TransactionGuardDialog
        open
        reason="close-tab"
        pendingStatements={1}
        pending="commit"
        onCancelPending={onCancelPending}
        onCommit={vi.fn()}
        onRollback={vi.fn()}
        onOpenChange={onOpenChange}
      />,
    )
    expect(screen.getByRole('button', { name: 'Committing…' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Roll back' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onCancelPending).toHaveBeenCalledOnce()
    expect(onOpenChange).not.toHaveBeenCalled()
  })
})
