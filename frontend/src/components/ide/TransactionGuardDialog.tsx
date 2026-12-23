import type { ComponentProps } from 'react'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '#/components/ui/alert-dialog'

export type TransactionGuardReason =
  'switch-to-auto' | 'close-connection' | 'close-tab' | 'switch-connection'

const REASON_COPY: Record<
  TransactionGuardReason,
  { title: string; description: string | ((connection: string) => string) }
> = {
  'switch-to-auto': {
    title: 'Commit or roll back before switching to auto-commit?',
    description:
      'This connection has an open transaction. Switching to auto-commit requires resolving it first.',
  },
  'close-connection': {
    title: 'Commit or roll back before closing?',
    description:
      'This connection has an open transaction. Closing without resolving it will roll back every uncommitted change.',
  },
  'close-tab': {
    title: 'Commit or roll back before closing this tab?',
    description: (connection) =>
      `This is the last editor tab on ${connection}, which has an open transaction. The tab closes once the transaction is committed or rolled back.`,
  },
  'switch-connection': {
    title: 'Commit or roll back before switching the connection?',
    description: (connection) =>
      `This is the last editor tab on ${connection}, which has an open transaction. The tab switches once the transaction is committed or rolled back.`,
  },
}

export type TransactionGuardDialogProps = {
  open: boolean
  reason: TransactionGuardReason
  /** Names the connection where the user cannot tell which one is meant. */
  connectionName?: string
  pendingStatements: number
  /** Set while the commit or rollback runs. Cancel then calls
   *  `onCancelPending` instead of closing the dialog. */
  pending?: 'commit' | 'rollback'
  onCancelPending?: () => void
  onCommit: () => void
  onRollback: () => void
  onOpenChange: NonNullable<ComponentProps<typeof AlertDialog>['onOpenChange']>
}

/** Blocks switching Manual→Auto or closing the last tab/disconnecting while
 *  a transaction is open, mirroring UnsafeQueryDialog's Cancel/confirm shape
 *  but with two destructive actions (Commit, Rollback) instead of one. */
export function TransactionGuardDialog({
  open,
  reason,
  connectionName,
  pendingStatements,
  pending,
  onCancelPending,
  onCommit,
  onRollback,
  onOpenChange,
}: TransactionGuardDialogProps) {
  const { title, description } = REASON_COPY[reason]
  return (
    <AlertDialog
      open={open}
      onOpenChange={(nextOpen, details) => {
        if (pending && !nextOpen) {
          details.cancel()
          onCancelPending?.()
          return
        }
        onOpenChange(nextOpen, details)
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>
            {typeof description === 'string'
              ? description
              : description(connectionName ?? 'this connection')}{' '}
            {pendingStatements} statement{pendingStatements === 1 ? '' : 's'} pending.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel variant="ghost">Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="outline"
            disabled={pending !== undefined}
            onClick={onRollback}
          >
            {pending === 'rollback' ? 'Rolling back…' : 'Roll back'}
          </AlertDialogAction>
          <AlertDialogAction variant="default" disabled={pending !== undefined} onClick={onCommit}>
            {pending === 'commit' ? 'Committing…' : 'Commit'}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
