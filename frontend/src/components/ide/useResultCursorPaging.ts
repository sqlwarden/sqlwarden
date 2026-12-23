import { useRef } from 'react'
import { ApiError } from '#/lib/api/errors'
import { fetchConnectionCursorPage } from '#/lib/api/query'
import { applyCursorPageError, mergeCursorPage } from './cursorPaging'
import { cancelEffectOf } from './cancelEffect'
import { forgetSession, useRefreshTransactionState } from './transactionState'
import { useIde, useIdeStoreApi, type QueryResult } from './useIdeStore'

type SuccessfulQueryResult = Extract<QueryResult, { status: 'ok' }>

type ResultCursorPagingOptions = {
  activeTabId?: string
  connectionId?: number
  index: number
  orgSlug: string
  result: SuccessfulQueryResult
  runId: string
  workspaceId: number
}

export function useResultCursorPaging({
  activeTabId,
  connectionId,
  index,
  orgSlug,
  result,
  runId,
  workspaceId,
}: ResultCursorPagingOptions) {
  const fetchingRef = useRef(false)
  const store = useIdeStoreApi()
  const setRunStatementResult = useIde((state) => state.setRunStatementResult)
  const refreshTransactionState = useRefreshTransactionState(orgSlug, workspaceId)
  const cursorId = result.data.query_cursor_id
  const canFetchMore = Boolean(
    activeTabId &&
    connectionId &&
    cursorId &&
    result.data.exhausted === false &&
    !result.isFetchingNextPage,
  )

  async function fetchNextPage() {
    if (!activeTabId || !connectionId || !cursorId || !canFetchMore || fetchingRef.current) {
      return
    }

    fetchingRef.current = true
    const sessionId = store.getState().sessions[connectionId]
    setRunStatementResult(activeTabId, runId, index, {
      ...result,
      isFetchingNextPage: true,
      cursorMessage: undefined,
    })

    try {
      const page = await fetchConnectionCursorPage(
        orgSlug,
        workspaceId,
        connectionId,
        cursorId,
        result.data.page_size,
      )
      setRunStatementResult(activeTabId, runId, index, mergeCursorPage(result, page, cursorId))
    } catch (error) {
      setRunStatementResult(activeTabId, runId, index, applyCursorPageError(result, error))
      if (cancelEffectOf(error)?.sessionClosed) forgetSession(store, connectionId, sessionId)
      else if (error instanceof ApiError) void refreshTransactionState(connectionId)
    } finally {
      fetchingRef.current = false
    }
  }

  return {
    canFetchMore,
    fetchNextPage,
  }
}
