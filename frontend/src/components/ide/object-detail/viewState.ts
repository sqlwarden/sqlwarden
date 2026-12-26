import { errorMessage } from '#/lib/api/errors'
import { isApiError, isSessionRequired } from '#/lib/api/errors'

export type ObjectViewState =
  | { kind: 'no-session' }
  | { kind: 'loading' }
  | { kind: 'unsupported' }
  | { kind: 'forbidden' }
  | { kind: 'error'; message: string }
  | { kind: 'ready' }

export interface ResolveInput {
  hasSession: boolean
  isLoading: boolean
  error: unknown
  hasData: boolean
}

/** Maps the detail query's status into a single view state. A missing database
 *  session always wins — even over cached data — so an ended session shows the
 *  reconnect pane instead of stale content with silently broken sub-queries.
 *  With an open session, cached data renders (`ready`) even while a fresh
 *  refetch is in flight; 403/410/501 collapse to the matching non-data state. */
export function resolveObjectViewState({
  hasSession,
  isLoading,
  error,
  hasData,
}: ResolveInput): ObjectViewState {
  if (!hasSession) return { kind: 'no-session' }
  if (hasData) return { kind: 'ready' }
  if (error) {
    if (isSessionRequired(error)) return { kind: 'no-session' }
    if (isApiError(error)) {
      if (error.status === 501) return { kind: 'unsupported' }
      if (error.status === 403) return { kind: 'forbidden' }
      if (error.status === 410) return { kind: 'no-session' }
    }
    return { kind: 'error', message: errorMessage(error, 'Failed to load object details.') }
  }
  if (isLoading) return { kind: 'loading' }
  return { kind: 'error', message: 'Object not found, or you do not have access to it.' }
}
