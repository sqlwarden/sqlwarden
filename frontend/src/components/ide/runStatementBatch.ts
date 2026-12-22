import { errorMessage, isApiError } from '#/lib/api/errors'
import type { ExplainMode } from '#/lib/api/queries/database'
import type { ResultSet, UnsafeStatement } from '#/lib/api/types'
import type { PendingUnsafeQuery, QueryResult, TransactionState } from './useIdeStore'

export type RecordHistoryInput = {
  sqlText: string
  status: 'ok' | 'error' | 'cancelled'
  errorMessage?: string
  durationMs: number
  rowsAffected: number
}

export function isQueryAbort(error: unknown) {
  return error instanceof Error && error.name === 'AbortError'
}

export type BatchExecutionDependencies = {
  ensureSession: <T>(
    connectionId: number,
    run: (sessionId: string) => Promise<T>,
    signal?: AbortSignal,
  ) => Promise<T>
  runStatement: (
    sessionId: string,
    sql: string,
    confirmUnsafe: boolean,
    signal: AbortSignal,
  ) => Promise<ResultSet>
  beginRun: (tabId: string, sqls: string[]) => string
  setRunStatementResult: (tabId: string, runId: string, index: number, result: QueryResult) => void
  markRunRemainingSkipped: (tabId: string, runId: string, fromIndex: number) => void
  setRunning: (tabId: string, running: boolean) => void
  setController: (tabId: string, controller: AbortController | null) => void
  setPendingConfirmation: (tabId: string, pending: PendingUnsafeQuery) => void
  recordHistory: (entry: RecordHistoryInput) => void
  setTransactionState: (connectionId: number, state: TransactionState) => void
  /** Refetches transaction status from the backend. Called after a statement
   *  fails or is cancelled — a failed statement may still have opened a
   *  transaction backend-side before erroring, and a cancellation can end the
   *  session (rolling back any open transaction); the response envelope
   *  used for the success path doesn't exist in either case, so the local
   *  store can only be brought back in sync by asking the backend. */
  refreshTransactionState: (connectionId: number) => Promise<void>
}

export type BatchExecutionRequest = {
  tabId: string
  connectionId: number
  sqls: string[]
  explain?: ExplainMode
  controller: AbortController
  /** True once the user asked to stop the batch. The statement in flight still
   *  reports its own outcome; no later statement starts. */
  isCancelRequested?: () => boolean
  /** An existing run to resume into (e.g. from confirmAt). Omit to start a new run. */
  runId?: string
  startAt?: number
  confirmUnsafeAt?: number
}

const UNSAFE_QUERY_CONFIRMATION_REQUIRED = 'unsafe_query_confirmation_required'

const CANCEL_UNCONFIRMED_MESSAGE =
  'Cancel was requested, but the database did not confirm that the query stopped. It may still be running.'

/** Whether a failed statement was stopped by a cancel, and whether the database
 *  confirmed it. `sent` is false when its request never left the browser. */
function cancelOutcome(error: unknown, sent: boolean): 'confirmed' | 'unconfirmed' | undefined {
  if (isQueryAbort(error)) return sent ? 'unconfirmed' : 'confirmed'
  if (!isApiError(error)) return undefined
  if (error.code === 'query_cancelled') return 'confirmed'
  if (error.code === 'query_cancel_unconfirmed') return 'unconfirmed'
  return undefined
}

/** Runs every statement in `request.sqls` sequentially over one session as one
 *  run, stopping on the first error, cancel, or unconfirmed unsafe statement.
 *  Resolves to the run's id. */
export async function runStatementBatch(
  request: BatchExecutionRequest,
  deps: BatchExecutionDependencies,
): Promise<string> {
  const { tabId, connectionId, sqls, controller, confirmUnsafeAt } = request

  const runId = request.runId ?? deps.beginRun(tabId, sqls)
  const startAt = request.startAt ?? 0
  const isCancelRequested = request.isCancelRequested ?? (() => false)

  deps.setController(tabId, controller)
  deps.setRunning(tabId, true)

  try {
    for (let i = startAt; i < sqls.length; i++) {
      const sql = sqls[i]
      deps.setRunStatementResult(tabId, runId, i, { status: 'running', sql })
      let sent = false

      try {
        const result = await deps.ensureSession(
          connectionId,
          (sessionId) => {
            sent = !controller.signal.aborted
            return deps.runStatement(sessionId, sql, i === confirmUnsafeAt, controller.signal)
          },
          controller.signal,
        )
        deps.setRunStatementResult(tabId, runId, i, {
          status: 'ok',
          data: result,
          durationMs: result.duration_ms,
          sql,
          connectionId,
        })
        // Defensive: a stale/mismatched backend build could omit `transaction`
        // even though the current API always sends it — don't let that crash
        // an otherwise-successful run.
        if (result.transaction) {
          deps.setTransactionState(connectionId, {
            mode: result.transaction.mode,
            open: result.transaction.open,
            pendingStatements: result.transaction.pending_statements,
            statements: result.transaction.statements,
          })
        }
        deps.recordHistory({
          sqlText: sql,
          status: 'ok',
          durationMs: result.duration_ms,
          rowsAffected: result.rows_affected ?? 0,
        })
        if (isCancelRequested()) {
          deps.markRunRemainingSkipped(tabId, runId, i + 1)
          return runId
        }
      } catch (error) {
        const refusedAsUnsafe =
          isApiError(error) && error.code === UNSAFE_QUERY_CONFIRMATION_REQUIRED
        if (refusedAsUnsafe && !isCancelRequested()) {
          deps.setRunStatementResult(tabId, runId, i, { status: 'pending', sql })
          deps.setPendingConfirmation(tabId, {
            sql,
            statements: (error.details as UnsafeStatement[] | undefined) ?? [],
            runId,
            statementIndex: i,
            sqls,
            connectionId,
            explain: request.explain,
          })
          return runId
        }
        const cancelled = refusedAsUnsafe ? 'confirmed' : cancelOutcome(error, sent)
        if (cancelled) {
          const unconfirmed = cancelled === 'unconfirmed'
          deps.setRunStatementResult(tabId, runId, i, {
            status: 'cancelled',
            sql,
            ...(unconfirmed && { unconfirmed }),
          })
          deps.recordHistory({
            sqlText: sql,
            ...(unconfirmed
              ? { status: 'error', errorMessage: CANCEL_UNCONFIRMED_MESSAGE }
              : { status: 'cancelled' }),
            durationMs: 0,
            rowsAffected: 0,
          })
          deps.markRunRemainingSkipped(tabId, runId, i + 1)
          void deps.refreshTransactionState(connectionId)
          return runId
        }
        const message = errorMessage(error, 'Query failed')
        deps.setRunStatementResult(tabId, runId, i, { status: 'error', message, sql })
        deps.recordHistory({
          sqlText: sql,
          status: 'error',
          errorMessage: message,
          durationMs: 0,
          rowsAffected: 0,
        })
        deps.markRunRemainingSkipped(tabId, runId, i + 1)
        void deps.refreshTransactionState(connectionId)
        return runId
      }
    }
  } finally {
    deps.setController(tabId, null)
    deps.setRunning(tabId, false)
  }

  return runId
}
