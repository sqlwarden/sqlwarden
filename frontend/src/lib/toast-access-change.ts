import { toast } from 'sonner'
import type { AccessChange } from '#/lib/api/access-change'

/** Confirms a saved update or removal and says when some database sessions are still open. */
export function toastAccessChange(message: string, { sessionsPending }: AccessChange) {
  if (!sessionsPending) {
    toast.success(message)
    return
  }
  toast.success(message, {
    description: 'Some database sessions are still open. SQLWarden is ending them.',
  })
}
