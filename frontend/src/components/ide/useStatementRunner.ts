import { useCallback } from 'react'
import {
  runStatementBatch,
  type BatchExecutionDependencies,
  type BatchExecutionRequest,
} from './runStatementBatch'
import { notifyIfDownloadActive } from './exports/activeDownloads'
import { useCancelStatement } from './useCancelStatement'
import { useIdeStoreApi } from './useIdeStore'

/** The connection each running statement uses, keyed by the controller held in
 *  the store's `abortControllers`. Shared by all hook instances, so the toolbar
 *  can cancel a run that the editor context menu started. */
const runningConnections = new WeakMap<AbortController, number>()

export function useStatementRunner(
  orgSlug: string,
  workspaceId: number,
  tabId: string | undefined,
) {
  const store = useIdeStoreApi()
  const cancelStatement = useCancelStatement(orgSlug, workspaceId)

  const execute = useCallback(
    async (
      request: Omit<BatchExecutionRequest, 'controller'>,
      deps: BatchExecutionDependencies,
    ) => {
      notifyIfDownloadActive(request.connectionId)
      const controller = new AbortController()
      runningConnections.set(controller, request.connectionId)
      try {
        return await runStatementBatch({ ...request, controller }, deps)
      } finally {
        runningConnections.delete(controller)
      }
    },
    [],
  )

  const cancel = useCallback(() => {
    if (!tabId) return
    const controller = store.getState().abortControllers[tabId]
    if (!controller || controller.signal.aborted) return
    const connectionId = runningConnections.get(controller)
    if (connectionId !== undefined) cancelStatement(connectionId, controller)
  }, [cancelStatement, store, tabId])

  return { execute, cancel }
}
