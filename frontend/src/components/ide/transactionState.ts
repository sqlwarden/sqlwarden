import { useCallback, useEffect, useRef } from 'react'
import { getConnectionTransactionStatus } from '#/lib/api/queries/database'
import type { TransactionStatusResponse } from '#/lib/api/types'
import { useIde, useIdeStoreApi, type TransactionState } from './useIdeStore'

export const DEFAULT_TRANSACTION_STATE: TransactionState = {
  mode: 'auto',
  open: false,
  pendingStatements: 0,
  statements: [],
}

export function toTransactionState(response: TransactionStatusResponse): TransactionState {
  return {
    mode: response.mode,
    open: response.open,
    pendingStatements: response.pending_statements,
    statements: response.statements,
    ...(response.stopped_cursors && { stoppedCursors: response.stopped_cursors }),
  }
}

/**
 * Refreshes a connection's transaction state from the backend, the source of
 * truth for whether a transaction is open. Needed wherever local state can
 * drift: a failed statement (the backend opened the transaction before the
 * statement failed), a cancellation (which ends the database session when the
 * engine cannot cancel one statement), and hydration of a newly active session.
 *
 * A missing or dead session cannot have an open transaction, so both reset the
 * connection to the auto-commit default rather than leaving stale pending
 * counts on screen.
 */
export function useRefreshTransactionState(orgSlug: string, workspaceId: number) {
  const store = useIdeStoreApi()

  return useCallback(
    async (connectionId: number) => {
      const { sessions, setTransactionState } = store.getState()
      const sessionId = sessions[connectionId]
      if (!sessionId) {
        setTransactionState(connectionId, DEFAULT_TRANSACTION_STATE)
        return
      }
      try {
        const status = await getConnectionTransactionStatus(
          orgSlug,
          workspaceId,
          connectionId,
          sessionId,
        )
        store.getState().setTransactionState(connectionId, toTransactionState(status))
      } catch {
        store.getState().setTransactionState(connectionId, DEFAULT_TRANSACTION_STATE)
      }
    },
    [orgSlug, workspaceId, store],
  )
}

/**
 * Hydrates transaction state whenever a database session becomes active for a
 * connection — tab mount, switching to a tab on an already-connected
 * connection, and reconnect (a new session id). Without this the store would
 * show auto-commit defaults for a connection another tab or a previous page
 * load left in manual commit mode with an open transaction.
 */
export function useTransactionHydration(
  orgSlug: string,
  workspaceId: number,
  connectionId: number | undefined,
  sessionId: string | undefined,
) {
  const refresh = useRefreshTransactionState(orgSlug, workspaceId)

  useEffect(() => {
    if (!connectionId || !sessionId) return
    void refresh(connectionId)
  }, [connectionId, sessionId, refresh])
}

/**
 * Hydrates the transaction state of every database session in the workspace,
 * also of connections without a visible tab. After a page reload, the warnings about
 * open transactions depend on it before the user has visited each tab.
 */
export function useWorkspaceTransactionHydration(
  orgSlug: string,
  workspaceId: number,
  connectionIds: number[] | undefined,
) {
  const refresh = useRefreshTransactionState(orgSlug, workspaceId)
  const sessions = useIde((s) => s.sessions)
  const hydrated = useRef(new Map<number, string>())

  useEffect(() => {
    for (const connectionId of connectionIds ?? []) {
      const sessionId = sessions[connectionId]
      if (!sessionId || hydrated.current.get(connectionId) === sessionId) continue
      hydrated.current.set(connectionId, sessionId)
      void refresh(connectionId)
    }
  }, [connectionIds, refresh, sessions])
}
