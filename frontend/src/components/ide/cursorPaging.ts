import { ApiError, errorMessage } from '#/lib/api/errors'
import type { ResultSet } from '#/lib/api/types'
import type { QueryResult } from './useIdeStore'

export type SuccessfulQueryResult = Extract<QueryResult, { status: 'ok' }>

export function mergeCursorPage(
  result: SuccessfulQueryResult,
  page: ResultSet,
  currentCursorId: string,
): SuccessfulQueryResult {
  const rows = [...(result.data.rows ?? []), ...(page.rows ?? [])]
  const exhausted = page.exhausted ?? true
  const durationMs = result.durationMs + page.duration_ms

  return {
    ...result,
    isFetchingNextPage: false,
    cursorMessage: undefined,
    durationMs,
    lastPageDurationMs: page.duration_ms,
    data: {
      ...result.data,
      rows,
      rows_returned: rows.length,
      bytes_returned: result.data.bytes_returned + page.bytes_returned,
      duration_ms: durationMs,
      truncated: result.data.truncated || page.truncated,
      truncation_reason: page.truncation_reason ?? result.data.truncation_reason,
      query_cursor_id: exhausted ? undefined : (page.query_cursor_id ?? currentCursorId),
      exhausted,
      page_size: page.page_size ?? result.data.page_size,
    },
  }
}

/** Row-count status text for the results status bar. `exhausted` is
 *  undefined for result fixtures that never went through the cursor
 *  pipeline (e.g. tests), in which case the plain count is shown without
 *  claiming to know whether more rows exist. */
export function resultRowCountLabel(rowCount: number, exhausted: boolean | undefined): string {
  const noun = rowCount === 1 ? 'row' : 'rows'
  if (exhausted === undefined) return `${rowCount} ${noun}`
  if (exhausted) return `All ${rowCount} ${noun} fetched`
  return `Fetched ${rowCount} ${noun}`
}

export function applyCursorPageError(
  result: SuccessfulQueryResult,
  error: unknown,
): SuccessfulQueryResult {
  const code = error instanceof ApiError ? error.code : undefined
  const expired = code === 'query_cursor_unavailable'
  // A cancelled fetch ends the cursor as well.
  const cancelled = code === 'query_cancelled' || code === 'query_cancel_unconfirmed'
  const ended = expired || cancelled
  return {
    ...result,
    isFetchingNextPage: false,
    cursorMessage: expired
      ? 'Cursor expired. Run the query again.'
      : errorMessage(error, 'Failed to load more rows.'),
    data: {
      ...result.data,
      query_cursor_id: ended ? undefined : result.data.query_cursor_id,
      exhausted: ended ? true : result.data.exhausted,
    },
  }
}
