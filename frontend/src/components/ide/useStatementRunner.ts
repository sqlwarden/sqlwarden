import { useCallback } from 'react'
import {
  runStatementBatch,
  type BatchExecutionDependencies,
  type BatchExecutionRequest,
} from './runStatementBatch'
import { notifyIfDownloadActive } from './exports/activeDownloads'
import { loadingPages, runningBatch, trackBatch, type RunningBatch } from './runningBatches'
import { useCancelStatement } from './useCancelStatement'
import { useIdeStoreApi } from './useIdeStore'

/** Cancels the running batch of a tab. Does nothing when none runs or a cancel
 *  was already requested. Does not ask; see `useCancelQuestion`. */
export function useCancelRunning(orgSlug: string, workspaceId: number) {
  const store = useIdeStoreApi()
  const cancelStatement = useCancelStatement(orgSlug, workspaceId)

  return useCallback(
    (tabId: string) => {
      const controller = store.getState().abortControllers[tabId]
      const batch = runningBatch(store.getState(), tabId)
      if (!controller || controller.signal.aborted || !batch || batch.settleCancel) return
      batch.settleCancel = cancelStatement(batch.connectionId, controller)
    },
    [cancelStatement, store],
  )
}

export function useStatementRunner(
  orgSlug: string,
  workspaceId: number,
  tabId: string | undefined,
) {
  const store = useIdeStoreApi()
  const cancelRunning = useCancelRunning(orgSlug, workspaceId)

  const execute = useCallback(
    async (
      request: Omit<BatchExecutionRequest, 'controller' | 'isCancelRequested'>,
      deps: BatchExecutionDependencies,
    ) => {
      notifyIfDownloadActive(request.connectionId)
      const controller = new AbortController()
      let end = () => {}
      const batch: RunningBatch = {
        connectionId: request.connectionId,
        ended: new Promise((resolve) => (end = resolve)),
        waitsFor: loadingPages(store.getState(), request.connectionId),
      }
      const untrack = trackBatch(controller, batch)
      const isCancelRequested = () => batch.settleCancel !== undefined
      try {
        return await runStatementBatch({ ...request, controller, isCancelRequested }, deps)
      } finally {
        batch.settleCancel?.()
        untrack()
        end()
      }
    },
    [store],
  )

  const cancel = useCallback(() => {
    if (tabId) cancelRunning(tabId)
  }, [cancelRunning, tabId])

  return { execute, cancel }
}
