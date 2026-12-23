import { useRef } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import {
  commitConnectionTransaction,
  rollbackConnectionTransaction,
  setConnectionTransactionMode,
} from '#/lib/api/queries/database'
import { errorMessage } from '#/lib/api/errors'
import type { TransactionStatusResponse } from '#/lib/api/types'
import { notifyIfDownloadActive } from './exports/activeDownloads'
import { toTransactionState, useRefreshTransactionState } from './transactionState'
import { useIde, useIdeStoreApi, type TransactionState } from './useIdeStore'

const DEFAULT_STATE: TransactionState = {
  mode: 'auto',
  open: false,
  pendingStatements: 0,
  statements: [],
}

export function useTransactionMode(
  orgSlug: string,
  workspaceId: number,
  connectionId: number | undefined,
  sessionId: string | undefined,
) {
  const state = useIde((s) =>
    connectionId ? (s.transactions[connectionId] ?? DEFAULT_STATE) : DEFAULT_STATE,
  )
  const setTransactionState = useIde((s) => s.setTransactionState)
  const store = useIdeStoreApi()
  const queryClient = useQueryClient()
  const controllerRef = useRef<AbortController | null>(null)
  const refreshTransactionState = useRefreshTransactionState(orgSlug, workspaceId)

  // A failed mode-switch/commit/rollback can mean the connection died — the
  // driver's own tx bookkeeping is gone at that point (see the backend's
  // CommitTransaction/RollbackTransaction), but this mutation's local state
  // never learns that. Without resyncing here, the UI keeps showing an open
  // transaction the user can neither commit nor roll back: every retry hits
  // the same dead connection and fails the same way.
  function resyncAfterError(error: unknown, fallbackMessage: string) {
    toast.error(errorMessage(error, fallbackMessage))
    if (connectionId) void refreshTransactionState(connectionId)
  }

  function applyStatus(data: TransactionStatusResponse) {
    if (connectionId) setTransactionState(connectionId, toTransactionState(data))
  }

  const modeMutation = useMutation({
    mutationFn: (mode: 'auto' | 'manual') => {
      if (!connectionId || !sessionId) throw new Error('No active database session')
      return setConnectionTransactionMode(orgSlug, workspaceId, connectionId, sessionId, mode)
    },
    onSuccess: applyStatus,
    onError: (error) => resyncAfterError(error, 'Failed to change transaction mode'),
  })

  // Aborting the request ends a commit or rollback that still waits for a
  // half-read result. One that has started completes, so only the server knows
  // the outcome.
  async function reportCancelled(action: 'Commit' | 'Rollback') {
    if (!connectionId) return
    await refreshTransactionState(connectionId)
    if (store.getState().transactions[connectionId]?.open) {
      toast.info(`${action} cancelled. The transaction is still open.`)
    } else {
      toast.error(
        `The transaction ended before the ${action.toLowerCase()} could be cancelled. Check your data.`,
      )
    }
  }

  function endError(action: 'Commit' | 'Rollback', error: unknown, fallbackMessage: string) {
    if (error instanceof Error && error.name === 'AbortError') void reportCancelled(action)
    else resyncAfterError(error, fallbackMessage)
  }

  const commitMutation = useMutation({
    mutationFn: (signal: AbortSignal) => {
      if (!connectionId || !sessionId) throw new Error('No active database session')
      return commitConnectionTransaction(orgSlug, workspaceId, connectionId, sessionId, signal)
    },
    onSuccess: (data) => {
      applyStatus(data)
      void queryClient.invalidateQueries()
    },
    onError: (error) => endError('Commit', error, 'Failed to commit transaction'),
  })

  const rollbackMutation = useMutation({
    mutationFn: (signal: AbortSignal) => {
      if (!connectionId || !sessionId) throw new Error('No active database session')
      return rollbackConnectionTransaction(orgSlug, workspaceId, connectionId, sessionId, signal)
    },
    onSuccess: applyStatus,
    onError: (error) => endError('Rollback', error, 'Failed to roll back transaction'),
  })

  function switchToManual() {
    modeMutation.mutate('manual')
  }

  /** Returns 'blocked' without mutating if a transaction is open — the caller
   *  (TransactionControls) shows the Commit/Rollback/Cancel guard dialog in
   *  that case instead of calling this again. Reads live state off the store
   *  rather than the `state` closed over at render time: callers such as the
   *  guard dialog's onCommit/onRollback handlers call commit()/rollback()
   *  immediately before this, and by the time this runs `state` from the
   *  render that created the handler is stale. */
  async function switchToAuto(): Promise<'ok' | 'blocked'> {
    const liveState = connectionId
      ? (store.getState().transactions[connectionId] ?? DEFAULT_STATE)
      : DEFAULT_STATE
    if (liveState.open) return 'blocked'
    await modeMutation.mutateAsync('auto')
    return 'ok'
  }

  function newSignal(): AbortSignal {
    controllerRef.current = new AbortController()
    return controllerRef.current.signal
  }

  /** Ends a commit or rollback that has not started on the database yet. */
  function cancelPending() {
    controllerRef.current?.abort()
  }

  const pending = commitMutation.isPending
    ? ('commit' as const)
    : rollbackMutation.isPending
      ? ('rollback' as const)
      : undefined

  async function commit() {
    notifyIfDownloadActive(connectionId)
    await commitMutation.mutateAsync(newSignal())
  }

  async function rollback() {
    notifyIfDownloadActive(connectionId)
    await rollbackMutation.mutateAsync(newSignal())
  }

  return { state, pending, switchToManual, switchToAuto, commit, rollback, cancelPending }
}
