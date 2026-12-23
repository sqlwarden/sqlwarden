import { beforeEach, describe, expect, it, vi } from 'vitest'
import { stopClosedTabResults } from './closedTabResults'
import type { WindowTab } from './otherWindows'
import { createIdeStore, type EditorTab, type QueryResult } from './useIdeStore'

const mocks = vi.hoisted(() => ({ closeCursor: vi.fn() }))
vi.mock('#/lib/api/query', () => ({ closeConnectionQueryCursor: mocks.closeCursor }))

function tab(id: string): EditorTab {
  return {
    id,
    workspaceId: 3,
    title: id,
    kind: id.startsWith('scratch:') ? 'scratch' : 'file',
    content: '',
    connectionId: 7,
  }
}

function result(cursorId: string | undefined): QueryResult {
  return {
    status: 'ok',
    durationMs: 1,
    sql: 'select 1',
    connectionId: 7,
    data: {
      columns: [],
      rows: [],
      duration_ms: 1,
      truncated: false,
      rows_returned: 0,
      bytes_returned: 0,
      query_cursor_id: cursorId,
      exhausted: !cursorId,
      transaction: { mode: 'auto', open: false, pending_statements: 0, statements: [] },
    },
  }
}

describe('stopClosedTabResults', () => {
  let store: ReturnType<typeof createIdeStore>

  beforeEach(() => {
    mocks.closeCursor.mockReset().mockResolvedValue(undefined)
    store = createIdeStore('acme', 1, 'ephemeral')
  })

  /** Opens a tab with one half-read and one fully read result. */
  function openTab(id: string) {
    store.getState().openTab(tab(id))
    const runId = store.getState().beginRun(id, ['select 1', 'select 2'], 7)
    store.getState().setRunStatementResult(id, runId, 0, result(`cursor of ${id}`))
    store.getState().setRunStatementResult(id, runId, 1, result(undefined))
  }

  function watch(otherWindowTabs: WindowTab[] = []) {
    const query = vi.fn(() => Promise.resolve(otherWindowTabs))
    stopClosedTabResults(store, 'acme', query)
    return query
  }

  const stopped = () => mocks.closeCursor.mock.calls.map((call) => String(call[3]))

  it('stops the half-read results of a closed tab, and only those', async () => {
    openTab('scratch:3:1')
    openTab('scratch:3:2')
    watch()
    store.getState().closeTab('scratch:3:1')
    await vi.waitFor(() => expect(stopped()).toEqual(['cursor of scratch:3:1']))
    expect(mocks.closeCursor).toHaveBeenCalledWith('acme', 3, 7, 'cursor of scratch:3:1')
  })

  it('stops a result on the connection that ran it, after the tab switched to another', async () => {
    openTab('scratch:3:1')
    watch()
    store.getState().setTabConnection('scratch:3:1', 8, 'postgres')
    store.getState().closeTab('scratch:3:1')
    await vi.waitFor(() => expect(mocks.closeCursor).toHaveBeenCalledOnce())
    expect(mocks.closeCursor).toHaveBeenCalledWith('acme', 3, 7, 'cursor of scratch:3:1')
  })

  it('waits for the last pane that shows the tab', async () => {
    openTab('scratch:3:1')
    watch()
    const left = store.getState().activeGroupId[3]
    store.getState().splitActiveTab(3, left, 'scratch:3:1', 'right')
    const right = store.getState().activeGroupId[3]

    store.getState().closeTabInstance(left, 'scratch:3:1')
    expect(stopped()).toEqual([])
    store.getState().closeTabInstance(right, 'scratch:3:1')
    await vi.waitFor(() => expect(stopped()).toEqual(['cursor of scratch:3:1']))
  })

  it('leaves the results of a file that is open in another window alone', async () => {
    openTab('file:9')
    openTab('file:10')
    const query = watch([{ id: 'file:9', connectionId: 7 }])
    store.getState().closeTab('file:9')
    store.getState().closeTab('file:10')
    await vi.waitFor(() => expect(stopped()).toEqual(['cursor of file:10']))
    expect(query).toHaveBeenCalledTimes(2)
  })

  it('stops a console in another window too, because it closes there as well', async () => {
    openTab('scratch:3:1')
    const query = watch([{ id: 'scratch:3:1', connectionId: 7 }])
    store.getState().closeTab('scratch:3:1')
    await vi.waitFor(() => expect(stopped()).toEqual(['cursor of scratch:3:1']))
    expect(query).not.toHaveBeenCalled()
  })
})
