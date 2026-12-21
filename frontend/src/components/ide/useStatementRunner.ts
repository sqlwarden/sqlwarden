import { useCallback, useRef } from 'react'
import {
  runStatementBatch,
  type BatchExecutionDependencies,
  type BatchExecutionRequest,
} from './runStatementBatch'
import { notifyIfDownloadActive } from './exports/activeDownloads'
import { useCancelStatement } from './useCancelStatement'
import { useIdeStoreApi } from './useIdeStore'

export function useStatementRunner(
  orgSlug: string,
  workspaceId: number,
  tabId: string | undefined,
) {
  const store = useIdeStoreApi()
  const cancelStatement = useCancelStatement(orgSlug, workspaceId)
  const owned = useRef(new WeakMap<AbortController, number>())

  const execute = useCallback(
    async (
      request: Omit<BatchExecutionRequest, 'controller'>,
      deps: BatchExecutionDependencies,
    ) => {
      notifyIfDownloadActive(request.connectionId)
      const controller = new AbortController()
      owned.current.set(controller, request.connectionId)
      try {
        return await runStatementBatch({ ...request, controller }, deps)
      } finally {
        owned.current.delete(controller)
      }
    },
    [],
  )

  const cancel = useCallback(() => {
    if (!tabId) return
    const controller = store.getState().abortControllers[tabId]
    if (!controller || controller.signal.aborted) return
    const connectionId = owned.current.get(controller)
    if (connectionId !== undefined) cancelStatement(connectionId, controller)
  }, [cancelStatement, store, tabId])

  return { execute, cancel }
}
