import { useCallback } from 'react'
import {
  runStatementBatch,
  type BatchExecutionDependencies,
  type BatchExecutionRequest,
} from './runStatementBatch'
import { notifyIfDownloadActive } from './exports/activeDownloads'
import { useCancelStatement } from './useCancelStatement'
import { useIdeStoreApi } from './useIdeStore'

type RunningBatch = {
  connectionId: number
  /** Set once Cancel was requested. Call it when the batch has ended. */
  settleCancel?: () => void
}

/** The running batches, keyed by the controller held in the store's
 *  `abortControllers`. Shared by all hook instances, so the toolbar can cancel a
 *  run that the editor context menu started. */
const runningBatches = new WeakMap<AbortController, RunningBatch>()

export function useStatementRunner(
  orgSlug: string,
  workspaceId: number,
  tabId: string | undefined,
) {
  const store = useIdeStoreApi()
  const cancelStatement = useCancelStatement(orgSlug, workspaceId)

  const execute = useCallback(
    async (
      request: Omit<BatchExecutionRequest, 'controller' | 'isCancelRequested'>,
      deps: BatchExecutionDependencies,
    ) => {
      notifyIfDownloadActive(request.connectionId)
      const controller = new AbortController()
      const batch: RunningBatch = { connectionId: request.connectionId }
      runningBatches.set(controller, batch)
      const isCancelRequested = () => batch.settleCancel !== undefined
      try {
        return await runStatementBatch({ ...request, controller, isCancelRequested }, deps)
      } finally {
        batch.settleCancel?.()
        runningBatches.delete(controller)
      }
    },
    [],
  )

  const cancel = useCallback(() => {
    if (!tabId) return
    const controller = store.getState().abortControllers[tabId]
    if (!controller || controller.signal.aborted) return
    const batch = runningBatches.get(controller)
    if (!batch || batch.settleCancel) return
    batch.settleCancel = cancelStatement(batch.connectionId, controller)
  }, [cancelStatement, store, tabId])

  return { execute, cancel }
}
