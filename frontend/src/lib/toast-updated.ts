import { toast } from 'sonner'
import type { RecordUpdate } from '#/lib/api/record-update'

/** Confirms a saved update and says when some database sessions are still open. */
export function toastUpdated(message: string, { sessionsPending }: RecordUpdate<unknown>) {
  if (!sessionsPending) {
    toast.success(message)
    return
  }
  toast.success(message, {
    description: 'Some database sessions are still open. SQLWarden is ending them.',
  })
}
