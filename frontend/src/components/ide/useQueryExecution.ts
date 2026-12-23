import { useCallback } from 'react'
import { toast } from 'sonner'
import { runConnectionQuery, type ExplainMode } from '#/lib/api/query'
import type { BatchExecutionDependencies, BatchExecutionRequest } from './runStatementBatch'
import { cancelEffectText, databaseProduct } from './cancelEffect'
import { runningBatch } from './runningBatches'
import { useEnsureSession } from './sessionErrors'
import { forgetSession, useRefreshTransactionState } from './transactionState'
import { useBeginRun } from './useBeginRun'
import { useHistoryRecorder } from './useHistoryRecorder'
import { useIde, useIdeStoreApi, type PendingUnsafeQuery } from './useIdeStore'
import { useStatementRunner } from './useStatementRunner'

/**
 * Runs statements for a tab. Several components mount this hook for the same
 * tab (the toolbar and the editor context menu), so anything a later confirm or
 * cancel needs lives outside the hook instance: a paused run in the IDE store,
 * a running one in `useStatementRunner`.
 */
export function useQueryExecution(
  orgSlug: string,
  workspaceId: number,
  tabId: string | undefined,
  connectionId: number | undefined,
) {
  const store = useIdeStoreApi()
  const ensureSession = useEnsureSession(orgSlug, workspaceId)
  const recordHistory = useHistoryRecorder(orgSlug, workspaceId, connectionId ?? 0)
  const beginRun = useBeginRun(orgSlug, workspaceId, tabId, connectionId)
  const isRunning = useIde((state) => Boolean(tabId && state.runningTabs[tabId]))
  const refreshTransactionState = useRefreshTransactionState(orgSlug, workspaceId)
  const { execute, cancel } = useStatementRunner(orgSlug, workspaceId, tabId)

  const executeBatch = useCallback(
    (request: Omit<BatchExecutionRequest, 'controller'>) => {
      const actions = store.getState()
      const product = databaseProduct(actions, request.connectionId)
      const deps: BatchExecutionDependencies = {
        ensureSession,
        runStatement: (sessionId, sql, confirmUnsafe, signal) =>
          runConnectionQuery(orgSlug, workspaceId, request.connectionId, sessionId, sql, {
            useCursor: true,
            confirmUnsafe,
            explain: request.explain,
            signal,
          }),
        beginRun: (_tabId, sqls) => beginRun(sqls, request.connectionId),
        setRunStatementResult: actions.setRunStatementResult,
        markRunRemainingSkipped: actions.markRunRemainingSkipped,
        setRunning: actions.setTabRunning,
        setController: actions.setTabController,
        setPendingConfirmation: actions.setPendingConfirmation,
        recordHistory: (entry) => recordHistory(entry, request.connectionId),
        setTransactionState: actions.setTransactionState,
        refreshTransactionState,
        sessionClosed: (id, sessionId) => forgetSession(store, id, sessionId),
        reportCancelEffect: (tabId, effect, shown) => {
          const state = store.getState()
          const closing = runningBatch(state, tabId)?.tabCloses
          if (shown && !closing && state.tabs.some((tab) => tab.id === tabId)) return
          const text = cancelEffectText(effect, product)
          if (text) toast.warning(text, { duration: Infinity })
        },
      }
      return execute(request, deps)
    },
    [
      beginRun,
      ensureSession,
      execute,
      orgSlug,
      recordHistory,
      refreshTransactionState,
      store,
      workspaceId,
    ],
  )

  const runAll = useCallback(
    async (
      sqls: string[],
      options: { explain?: ExplainMode; connectionId?: number } = {},
    ): Promise<void> => {
      const targetConnectionId = options.connectionId ?? connectionId
      if (!tabId || !targetConnectionId || sqls.length === 0) return
      const state = store.getState()
      if (state.runningTabs[tabId]) return

      state.abortControllers[tabId]?.abort()
      // A paused run cannot be resumed once a newer run replaces it.
      state.abandonPendingRunConfirmation(tabId)
      const runId = beginRun(sqls, targetConnectionId)
      await executeBatch({
        tabId,
        connectionId: targetConnectionId,
        sqls,
        runId,
        explain: options.explain,
      })
    },
    [beginRun, connectionId, executeBatch, store, tabId],
  )

  const run = useCallback(
    (sql: string, explain?: ExplainMode, connectionOverrideId?: number) =>
      runAll([sql], { explain, connectionId: connectionOverrideId }),
    [runAll],
  )

  /** Resumes the paused run the user was shown, on the connection it started on.
   *  Does nothing if that pause was already confirmed, dismissed or replaced. */
  const confirmPending = useCallback(
    async (pending: PendingUnsafeQuery): Promise<void> => {
      if (!tabId) return
      const state = store.getState()
      if (state.pendingConfirmations[tabId] !== pending || state.runningTabs[tabId]) return
      state.clearPendingConfirmation(tabId)
      await executeBatch({
        tabId,
        connectionId: pending.connectionId,
        sqls: pending.sqls,
        explain: pending.explain,
        runId: pending.runId,
        startAt: pending.statementIndex,
        confirmUnsafeAt: pending.statementIndex,
      })
    },
    [executeBatch, store, tabId],
  )

  return { cancel, confirmPending, isRunning, run, runAll }
}
