import { useCallback } from 'react'
import { cancelConnectionStatement } from '#/lib/api/query'
import { useIdeStoreApi } from './useIdeStore'

async function requestCancel(send: () => Promise<unknown>): Promise<void> {
  try {
    await send()
  } catch {
    // Best-effort: a statement that already finished is not an error.
  }
}

/**
 * Stops a running foreground statement: asks the server to interrupt it on the
 * connection's session (which keeps the session and any open transaction), then
 * aborts the in-flight request. The server call is best-effort; a statement
 * that already finished is not an error, so failures are swallowed.
 */
export function useCancelStatement(orgSlug: string, workspaceId: number) {
  const store = useIdeStoreApi()

  return useCallback(
    (connectionId: number | undefined, controller: AbortController | undefined) => {
      const sessionId = connectionId ? store.getState().sessions[connectionId] : undefined
      if (connectionId && sessionId) {
        void requestCancel(() =>
          cancelConnectionStatement(orgSlug, workspaceId, connectionId, sessionId),
        )
      }
      controller?.abort()
    },
    [orgSlug, store, workspaceId],
  )
}
