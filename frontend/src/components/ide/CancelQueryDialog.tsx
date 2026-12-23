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

export type CancelQueryDialogProps = {
  /** The database product, such as "Oracle". */
  product?: string
  onKeepRunning: () => void
  onConfirm: () => void
}

/** Asks before a cancel that closes the database session and so rolls back
 *  uncommitted changes. The query runs on while the question is open. */
export function CancelQueryDialog({ product, onKeepRunning, onConfirm }: CancelQueryDialogProps) {
  return (
    <AlertDialog
      open
      onOpenChange={(open) => {
        if (!open) onKeepRunning()
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>Cancel and roll back your changes?</AlertDialogTitle>
          <AlertDialogDescription>
            {product ? `Cancelling on ${product}` : 'Cancelling on this database'} closes your
            database session and rolls back any uncommitted changes. The query keeps running until
            you decide.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel variant="ghost">Keep running</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={onConfirm}>
            Cancel and roll back
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
