import type { IdeState, QueryResult } from './useIdeStore'

export type RunningBatch = {
  connectionId: number
  /** Set once Cancel was requested. Call it when the batch has ended. */
  settleCancel?: () => void
  /** Resolves when the batch has ended, however it did. */
  ended: Promise<void>
  /** Pages that were loading when the batch started. In an open transaction the
   *  batch only waits, and has changed nothing, until they have arrived. */
  waitsFor: QueryResult[]
  /** Set when the tab closes as soon as the batch has ended, so that its
   *  result will not be seen. */
  tabCloses?: boolean
}

/** The running batches, keyed by the controller held in the store's
 *  `abortControllers`. Shared by all hook instances, so the toolbar can cancel a
 *  run that the editor context menu started. */
const runningBatches = new WeakMap<AbortController, RunningBatch>()

export function trackBatch(controller: AbortController, batch: RunningBatch): () => void {
  runningBatches.set(controller, batch)
  return () => runningBatches.delete(controller)
}

export function runningBatch(
  state: Pick<IdeState, 'abortControllers'>,
  tabId: string,
): RunningBatch | undefined {
  const controller = state.abortControllers[tabId]
  return controller && runningBatches.get(controller)
}

export function loadingPages(
  state: Pick<IdeState, 'resultRuns'>,
  connectionId: number,
): QueryResult[] {
  return Object.values(state.resultRuns)
    .flat()
    .flatMap((run) => run.results)
    .filter(
      (result) =>
        result.status === 'ok' && result.connectionId === connectionId && result.isFetchingNextPage,
    )
}

/**
 * Whether cancelling the tab's running query would cost the user uncommitted
 * changes, so that SQLWarden must ask first. The server decides this for the
 * open transaction: it is true when the engine cannot cancel one statement and
 * therefore closes the database session.
 *
 * False when a cancel was already requested, and while the query only waits for
 * a page of another result, because the server then ends just that wait.
 */
export function cancelDiscardsChanges(
  state: Pick<IdeState, 'abortControllers' | 'resultRuns' | 'sessions' | 'transactions'>,
  tabId: string,
): boolean {
  const batch = runningBatch(state, tabId)
  if (!batch || batch.settleCancel || !state.sessions[batch.connectionId]) return false
  const transaction = state.transactions[batch.connectionId]
  if (!transaction?.open || !transaction.cancelDiscardsChanges) return false
  const loading = loadingPages(state, batch.connectionId)
  return !batch.waitsFor.some((page) => loading.includes(page))
}
