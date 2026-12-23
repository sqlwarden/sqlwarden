import { useState, type ReactNode } from 'react'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from '#/components/ui/alert-dialog'
import { Button } from '#/components/ui/button'

/**
 * A button that removes something after a confirmation. The dialog stays open
 * until the server has answered, and shows why it refused.
 */
export function RemovalDialog({
  action,
  pendingAction,
  title,
  children,
  isPending,
  error,
  onConfirm,
  onOpen,
}: {
  /** Label of the button that opens the dialog and of the one that confirms it. */
  action: string
  pendingAction: string
  title: string
  /** What is lost. */
  children: ReactNode
  isPending: boolean
  error?: string
  onConfirm: () => void
  /** Clears the error of an earlier attempt. */
  onOpen: () => void
}) {
  const [isOpen, setIsOpen] = useState(false)

  return (
    <AlertDialog
      open={isOpen}
      onOpenChange={(open) => {
        if (isPending) return
        if (open) onOpen()
        setIsOpen(open)
      }}
    >
      <AlertDialogTrigger render={<Button variant="destructive" className="self-start" />}>
        {action}
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription
            render={<div />}
            className="flex flex-col gap-2 text-start text-pretty [&_ul]:flex [&_ul]:list-disc [&_ul]:flex-col [&_ul]:gap-1 [&_ul]:ps-4"
          >
            {children}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {error ? (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        ) : null}
        <AlertDialogFooter>
          <AlertDialogCancel variant="ghost" disabled={isPending}>
            Cancel
          </AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={isPending}
            focusableWhenDisabled
            className="aria-disabled:pointer-events-none aria-disabled:opacity-50"
            onClick={onConfirm}
          >
            {isPending ? pendingAction : action}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
