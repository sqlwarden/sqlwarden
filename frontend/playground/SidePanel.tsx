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
} from '#/components/ui/alert-dialog'
import { Button } from '#/components/ui/button'
import { Icon } from '#/lib/icons'

/** Details beside a list: a column on wide screens, an overlay on narrow ones. */
export function SidePanel({
  title,
  subtitle,
  mark,
  close,
  children,
}: {
  title: string
  subtitle: string
  mark: ReactNode
  close: () => void
  children: ReactNode
}) {
  return (
    <aside
      aria-label={title + ' details'}
      onKeyDown={(e) => {
        if (e.key === 'Escape') close()
      }}
      className="absolute inset-y-0 right-0 z-20 w-full max-w-sm shrink-0 overflow-auto border-l bg-card p-5 shadow-xl xl:static xl:w-96 xl:shadow-none"
    >
      <div className="flex items-start gap-3">
        {mark}
        <div className="min-w-0 flex-1">
          <h2 className="font-heading text-lg leading-tight font-semibold break-words">{title}</h2>
          <p className="mt-0.5 text-sm break-words text-muted-foreground">{subtitle}</p>
        </div>
        <Button autoFocus variant="ghost" size="icon-lg" aria-label="Close details" onClick={close}>
          <Icon name="cancel-01" />
        </Button>
      </div>
      <div className="mt-6 grid grid-cols-[minmax(0,1fr)] gap-7">{children}</div>
    </aside>
  )
}

export function PanelSection({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section>
      <h3 className="mb-1.5 text-sm font-medium">{title}</h3>
      {children}
    </section>
  )
}

export function ConfirmDialog({
  title,
  action,
  children,
  onConfirm,
  close,
}: {
  title: string
  action: string
  children: ReactNode
  onConfirm: () => void
  close: () => void
}) {
  return (
    <AlertDialog
      open
      onOpenChange={(open) => {
        if (!open) close()
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>{children}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel variant="ghost">Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            onClick={() => {
              close()
              onConfirm()
            }}
          >
            {action}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

export function ConfirmRemoval({
  label,
  title,
  children,
  onConfirm,
  quiet = false,
  outline = false,
}: {
  label: string
  title: string
  children: ReactNode
  onConfirm: () => void
  /** Quiet buttons sit in list rows, where a red button on each row would shout. */
  quiet?: boolean
  /** For actions that can be undone. */
  outline?: boolean
}) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button
        variant={quiet ? 'ghost' : outline ? 'outline' : 'destructive'}
        size={quiet ? 'default' : 'lg'}
        className={quiet ? 'shrink-0 text-muted-foreground' : 'w-full'}
        onClick={() => setOpen(true)}
      >
        {label}
      </Button>
      {open && (
        <ConfirmDialog
          title={title}
          action={label}
          onConfirm={onConfirm}
          close={() => setOpen(false)}
        >
          {children}
        </ConfirmDialog>
      )}
    </>
  )
}
