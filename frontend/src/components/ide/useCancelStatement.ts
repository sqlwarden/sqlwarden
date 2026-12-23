import { useCallback } from 'react'
import { cancelConnectionStatement } from '#/lib/api/query'
import { useIdeStoreApi } from './useIdeStore'

/** A cancel that reaches the server before the statement starts has no effect,
 *  so it is repeated until the statement's own request ends. */
export const CANCEL_RETRY_MS = 1000

/** How long to wait for the statement's own request to end. Longer than the
 *  time the server gives the database to confirm that it stopped. */
export const CANCEL_GIVE_UP_MS = 8000

/**
 * Stops a running foreground statement: asks the server to interrupt it on the
 * connection's database session, which keeps the session and any open
 * transaction when the engine can cancel one statement. The statement's own request
 * then reports whether the database stopped it, so it is not aborted right away. It is aborted, which leaves the outcome unknown,
 * when there is no session to ask, the server cannot be reached, or the request
 * does not end in time.
 *
 * Returns a function to call once the statement's request has ended.
 */
export function useCancelStatement(orgSlug: string, workspaceId: number) {
  const store = useIdeStoreApi()

  return useCallback(
    (connectionId: number, controller: AbortController): (() => void) => {
      const sessionId = store.getState().sessions[connectionId]
      if (!sessionId) {
        controller.abort()
        return () => {}
      }

      let settled = false
      const settle = () => {
        settled = true
        clearInterval(retry)
        clearTimeout(giveUp)
      }
      const abort = () => {
        if (settled) return
        settle()
        controller.abort()
      }
      const request = async () => {
        try {
          await cancelConnectionStatement(orgSlug, workspaceId, connectionId, sessionId)
        } catch {
          abort()
        }
      }
      const retry = setInterval(() => void request(), CANCEL_RETRY_MS)
      const giveUp = setTimeout(abort, CANCEL_GIVE_UP_MS)
      void request()
      return settle
    },
    [orgSlug, store, workspaceId],
  )
}
