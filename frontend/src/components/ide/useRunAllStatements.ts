import { useCallback, useRef } from 'react'
import { runConnectionQuery } from '#/lib/api/query'
import type { BatchExecutionDependencies } from './runStatementBatch'
import { useEnsureSession } from './sessionErrors'
import { useRefreshTransactionState } from './transactionState'
import { useBeginRun } from './useBeginRun'
import { useHistoryRecorder } from './useHistoryRecorder'
import { useIde } from './useIdeStore'
import { useStatementRunner } from './useStatementRunner'

export function useRunAllStatements(
  orgSlug: string,
  workspaceId: number,
  tabId: string | undefined,
  connectionId: number | undefined,
) {
  const ensureSession = useEnsureSession(orgSlug, workspaceId)
  const recordHistory = useHistoryRecorder(orgSlug, workspaceId, connectionId ?? 0)
  const beginRun = useBeginRun(orgSlug, workspaceId, tabId, connectionId)
  const previousController = useIde((state) => (tabId ? state.abortControllers[tabId] : undefined))
  const isRunning = useIde((state) => Boolean(tabId && state.runningTabs[tabId]))
  const pendingRunId = useIde((state) =>
    tabId ? state.pendingConfirmations[tabId]?.runId : undefined,
  )
  const setRunStatementResult = useIde((state) => state.setRunStatementResult)
  const markRunRemainingSkipped = useIde((state) => state.markRunRemainingSkipped)
  const setRunning = useIde((state) => state.setTabRunning)
  const setController = useIde((state) => state.setTabController)
  const setPendingConfirmation = useIde((state) => state.setPendingConfirmation)
  const setTransactionState = useIde((state) => state.setTransactionState)
  const refreshTransactionState = useRefreshTransactionState(orgSlug, workspaceId)
  const { execute, cancel } = useStatementRunner(orgSlug, workspaceId, tabId)

  const sqlsRef = useRef<string[]>([])
  const runIdRef = useRef('')

  const executeBatch = useCallback(
    (sqls: string[], options: { runId: string; startAt?: number; confirmUnsafeAt?: number }) => {
      if (!tabId || !connectionId) return Promise.resolve('')
      const deps: BatchExecutionDependencies = {
        ensureSession,
        runStatement: (sessionId, sql, confirmUnsafe, signal) =>
          runConnectionQuery(orgSlug, workspaceId, connectionId, sessionId, sql, {
            useCursor: true,
            confirmUnsafe,
            signal,
          }),
        beginRun: (_tabId, batchSqls) => beginRun(batchSqls),
        setRunStatementResult,
        markRunRemainingSkipped,
        setRunning,
        setController,
        setPendingConfirmation,
        recordHistory,
        setTransactionState,
        refreshTransactionState,
      }
      return execute({ tabId, connectionId, sqls, ...options }, deps)
    },
    [
      beginRun,
      connectionId,
      ensureSession,
      execute,
      markRunRemainingSkipped,
      orgSlug,
      recordHistory,
      refreshTransactionState,
      setController,
      setPendingConfirmation,
      setRunStatementResult,
      setRunning,
      setTransactionState,
      tabId,
      workspaceId,
    ],
  )

  const runAll = useCallback(
    async (sqls: string[]) => {
      if (!tabId || !connectionId || isRunning || sqls.length === 0) return

      previousController?.abort()
      sqlsRef.current = sqls

      const runId = beginRun(sqls)
      runIdRef.current = runId
      await executeBatch(sqls, { runId })
    },
    [beginRun, connectionId, executeBatch, isRunning, previousController, tabId],
  )

  const confirmAt = useCallback(
    async (index: number) => {
      if (!tabId || !connectionId) return
      if (!runIdRef.current || runIdRef.current !== pendingRunId) return
      const sqls = sqlsRef.current
      if (sqls.length === 0) return

      await executeBatch(sqls, {
        runId: runIdRef.current,
        startAt: index,
        confirmUnsafeAt: index,
      })
    },
    [connectionId, executeBatch, pendingRunId, tabId],
  )

  return { runAll, confirmAt, cancel, isRunning }
}
