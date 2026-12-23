import type { PropsWithChildren } from 'react'
import { act, renderHook, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '#/lib/api/errors'
import { cancelConnectionStatement } from '#/lib/api/query'
import type { ResultSet } from '#/lib/api/types'
import { toast } from 'sonner'
import { registerActiveDownload } from './exports/activeDownloads'
import { createIdeStore, IdeStoreContext } from './useIdeStore'
import { useQueryExecution } from './useQueryExecution'

const mocks = vi.hoisted(() => ({
  closeCursor: vi.fn(),
  ensureSession: vi.fn(),
  runQuery: vi.fn(),
  recordHistory: vi.fn(),
}))

vi.mock('#/lib/api/query', () => ({
  cancelConnectionStatement: vi.fn().mockResolvedValue(undefined),
  closeConnectionQueryCursor: mocks.closeCursor,
  runConnectionQuery: mocks.runQuery,
}))
vi.mock('./sessionErrors', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./sessionErrors')>()),
  useEnsureSession: () => mocks.ensureSession,
}))
vi.mock('sonner', () => ({ toast: { info: vi.fn(), error: vi.fn() } }))
vi.mock('./useHistoryRecorder', () => ({ useHistoryRecorder: () => mocks.recordHistory }))

const result: ResultSet = {
  columns: [{ name: 'id', type: 'integer', raw_type: 'int4', nullable: false }],
  rows: [[{ type: 'integer', integer: 1 }]],
  duration_ms: 4,
  truncated: false,
  rows_returned: 1,
  bytes_returned: 1,
  transaction: { mode: 'auto', open: false, pending_statements: 0, statements: [] },
}

describe('useQueryExecution', () => {
  beforeEach(() => {
    mocks.closeCursor.mockReset().mockResolvedValue(undefined)
    mocks.runQuery.mockReset().mockResolvedValue(result)
    mocks.recordHistory.mockReset()
    vi.mocked(toast.info).mockReset()
    mocks.ensureSession
      .mockReset()
      .mockImplementation(
        async (_connectionId: number, run: (sessionId: string) => Promise<unknown>) =>
          run('session-1'),
      )
  })

  function wrapper(store: ReturnType<typeof createIdeStore>) {
    return function Wrapper({ children }: PropsWithChildren) {
      return <IdeStoreContext.Provider value={store}>{children}</IdeStoreContext.Provider>
    }
  }

  it('toasts once when a download is active on the connection and still runs the statement', async () => {
    const unregister = registerActiveDownload(7, vi.fn())
    const store = createIdeStore('acme', 1, 'ephemeral')
    const { result: hook } = renderHook(() => useQueryExecution('acme', 3, 'query', 7), {
      wrapper: wrapper(store),
    })

    await act(async () => hook.current.run('select 1'))
    unregister()

    expect(toast.info).toHaveBeenCalledTimes(1)
    expect(mocks.runQuery).toHaveBeenCalled()
  })

  it('does not toast when no download is active', async () => {
    const store = createIdeStore('acme', 1, 'ephemeral')
    const { result: hook } = renderHook(() => useQueryExecution('acme', 3, 'query', 7), {
      wrapper: wrapper(store),
    })

    await act(async () => hook.current.run('select 1'))

    expect(toast.info).not.toHaveBeenCalled()
  })

  it('begins a run and executes the statement through the ensured session', async () => {
    const store = createIdeStore('acme', 1, 'ephemeral')
    const { result: hook } = renderHook(() => useQueryExecution('acme', 3, 'query', 7), {
      wrapper: wrapper(store),
    })

    await act(async () => hook.current.run('select 1'))

    expect(mocks.ensureSession).toHaveBeenCalledWith(
      7,
      expect.any(Function),
      expect.any(AbortSignal),
    )
    expect(mocks.runQuery).toHaveBeenCalledWith(
      'acme',
      3,
      7,
      'session-1',
      'select 1',
      expect.objectContaining({ useCursor: true, signal: expect.any(AbortSignal) }),
    )
    const runs = store.getState().resultRuns.query
    expect(runs).toHaveLength(1)
    expect(runs[0].results[0]).toEqual(
      expect.objectContaining({ status: 'ok', sql: 'select 1', connectionId: 7 }),
    )
    expect(store.getState().runningTabs.query).toBe(false)
    expect(store.getState().abortControllers.query).toBeUndefined()
    expect(store.getState().transactions[7]).toEqual({
      mode: 'auto',
      open: false,
      pendingStatements: 0,
      statements: [],
    })
  })

  it('passes the explain mode through to runConnectionQuery', async () => {
    const store = createIdeStore('acme', 1, 'ephemeral')
    const { result: hook } = renderHook(() => useQueryExecution('acme', 3, 'query', 7), {
      wrapper: wrapper(store),
    })

    await act(async () => hook.current.run('select 1', 'plain'))
    expect(mocks.runQuery).toHaveBeenLastCalledWith(
      'acme',
      3,
      7,
      'session-1',
      'select 1',
      expect.objectContaining({ explain: 'plain' }),
    )

    await act(async () => hook.current.run('select 1', 'analyze'))
    expect(mocks.runQuery).toHaveBeenLastCalledWith(
      'acme',
      3,
      7,
      'session-1',
      'select 1',
      expect.objectContaining({ explain: 'analyze' }),
    )

    await act(async () => hook.current.run('select 1'))
    expect(mocks.runQuery).toHaveBeenLastCalledWith(
      'acme',
      3,
      7,
      'session-1',
      'select 1',
      expect.objectContaining({ explain: undefined }),
    )
  })

  it('confirmPending reuses the explain mode from the run it resumes', async () => {
    const store = createIdeStore('acme', 1, 'ephemeral')
    mocks.runQuery.mockRejectedValueOnce(
      new ApiError('Confirm to run it anyway.', 422, {
        code: 'unsafe_query_confirmation_required',
        details: [],
      }),
    )
    const { result: hook } = renderHook(() => useQueryExecution('acme', 3, 'query', 7), {
      wrapper: wrapper(store),
    })

    await act(async () => hook.current.run('DELETE FROM widgets', 'analyze'))
    expect(store.getState().pendingConfirmations.query).toBeDefined()

    await act(async () => hook.current.confirmPending(store.getState().pendingConfirmations.query))

    expect(mocks.runQuery).toHaveBeenLastCalledWith(
      'acme',
      3,
      7,
      'session-1',
      'DELETE FROM widgets',
      expect.objectContaining({ confirmUnsafe: true, explain: 'analyze' }),
    )
  })

  it('ignores foreign controllers and unavailable or already-running tabs', async () => {
    const store = createIdeStore('acme', 1, 'ephemeral')
    const controller = new AbortController()
    store.setState({ sessions: { 7: 'session-1' }, abortControllers: { query: controller } })
    const hook = renderHook(() => useQueryExecution('acme', 3, 'query', 7), {
      wrapper: wrapper(store),
    })
    act(() => hook.result.current.cancel())
    expect(controller.signal.aborted).toBe(false)
    expect(cancelConnectionStatement).not.toHaveBeenCalled()

    store.setState({ runningTabs: { query: true } })
    await waitFor(() => expect(hook.result.current.isRunning).toBe(true))
    await act(async () => hook.result.current.run('select 1'))
    expect(mocks.runQuery).not.toHaveBeenCalled()

    const unavailable = renderHook(() => useQueryExecution('acme', 3, undefined, undefined), {
      wrapper: wrapper(store),
    })
    await act(async () => unavailable.result.current.run('select 1'))
    expect(mocks.ensureSession).not.toHaveBeenCalled()
  })

  it('confirmPending resumes the paused run with confirmUnsafe set', async () => {
    const store = createIdeStore('acme', 1, 'ephemeral')
    mocks.runQuery.mockRejectedValueOnce(
      new ApiError('Confirm to run it anyway.', 422, {
        code: 'unsafe_query_confirmation_required',
        details: [],
      }),
    )
    const { result: hook } = renderHook(() => useQueryExecution('acme', 3, 'query', 7), {
      wrapper: wrapper(store),
    })

    await act(async () => hook.current.run('DELETE FROM widgets'))
    const pending = store.getState().pendingConfirmations.query
    expect(pending).toBeDefined()

    await act(async () => hook.current.confirmPending(store.getState().pendingConfirmations.query))

    expect(mocks.runQuery).toHaveBeenLastCalledWith(
      'acme',
      3,
      7,
      'session-1',
      'DELETE FROM widgets',
      expect.objectContaining({ confirmUnsafe: true }),
    )
    const runs = store.getState().resultRuns.query
    expect(runs).toHaveLength(1)
    expect(runs[0].results[0]).toEqual(
      expect.objectContaining({ status: 'ok', sql: 'DELETE FROM widgets' }),
    )
  })

  it('runs every statement in order as one run and stores one ok result per index', async () => {
    const store = createIdeStore('acme', 1, 'ephemeral')
    const { result: hook } = renderHook(() => useQueryExecution('acme', 3, 'tab-1', 7), {
      wrapper: wrapper(store),
    })

    await act(async () => hook.current.runAll(['select 1', 'select 2']))

    expect(mocks.runQuery).toHaveBeenCalledTimes(2)
    expect(mocks.runQuery).toHaveBeenNthCalledWith(
      1,
      'acme',
      3,
      7,
      'session-1',
      'select 1',
      expect.objectContaining({ useCursor: true, confirmUnsafe: false }),
    )
    const runs = store.getState().resultRuns['tab-1']
    expect(runs).toHaveLength(1)
    const stored = runs[0].results
    expect(stored).toHaveLength(2)
    expect(stored[0]).toEqual(expect.objectContaining({ status: 'ok', sql: 'select 1' }))
    expect(stored[1]).toEqual(expect.objectContaining({ status: 'ok', sql: 'select 2' }))
    expect(store.getState().runningTabs['tab-1']).toBe(false)
  })

  it('resumes a paused Run All with its remaining statements', async () => {
    mocks.runQuery.mockRejectedValueOnce(
      new ApiError('Confirm to run it anyway.', 422, {
        code: 'unsafe_query_confirmation_required',
        details: [],
      }),
    )
    const store = createIdeStore('acme', 1, 'ephemeral')
    const { result: hook } = renderHook(() => useQueryExecution('acme', 3, 'tab-1', 7), {
      wrapper: wrapper(store),
    })

    await act(async () => hook.current.runAll(['DELETE FROM widgets', 'select 2']))
    const pending = store.getState().pendingConfirmations['tab-1']
    expect(pending).toEqual(expect.objectContaining({ statementIndex: 0 }))

    mocks.runQuery.mockResolvedValue(result)
    await act(async () =>
      hook.current.confirmPending(store.getState().pendingConfirmations['tab-1']),
    )

    expect(mocks.runQuery).toHaveBeenLastCalledWith(
      'acme',
      3,
      7,
      'session-1',
      'select 2',
      expect.objectContaining({ useCursor: true, confirmUnsafe: false }),
    )
    const runs = store.getState().resultRuns['tab-1']
    expect(runs).toHaveLength(1)
    expect(runs[0].id).toBe(pending?.runId)
    const stored = runs[0].results
    expect(stored[0]).toEqual(expect.objectContaining({ status: 'ok', sql: 'DELETE FROM widgets' }))
    expect(stored[1]).toEqual(expect.objectContaining({ status: 'ok', sql: 'select 2' }))
  })

  function pauseNextStatement() {
    mocks.runQuery.mockRejectedValueOnce(
      new ApiError('Confirm to run it anyway.', 422, {
        code: 'unsafe_query_confirmation_required',
        details: [],
      }),
    )
  }

  it('confirms a pause only once', async () => {
    const store = createIdeStore('acme', 1, 'ephemeral')
    pauseNextStatement()
    const { result: hook } = renderHook(() => useQueryExecution('acme', 3, 'query', 7), {
      wrapper: wrapper(store),
    })
    await act(async () => hook.current.run('DELETE FROM widgets'))
    const pending = store.getState().pendingConfirmations.query

    await act(() =>
      Promise.all([hook.current.confirmPending(pending), hook.current.confirmPending(pending)]),
    )

    expect(mocks.runQuery).toHaveBeenCalledTimes(2)
  })

  it('a new run replaces a pause, which can then no longer be confirmed', async () => {
    const store = createIdeStore('acme', 1, 'ephemeral')
    pauseNextStatement()
    const { result: hook } = renderHook(() => useQueryExecution('acme', 3, 'query', 7), {
      wrapper: wrapper(store),
    })
    await act(async () => hook.current.run('DELETE FROM widgets'))
    const pending = store.getState().pendingConfirmations.query

    await act(async () => hook.current.run('select 1'))
    expect(store.getState().pendingConfirmations.query).toBeUndefined()
    expect(store.getState().resultRuns.query[0].results[0]).toMatchObject({ status: 'skipped' })

    await act(async () => hook.current.confirmPending(pending))
    expect(mocks.runQuery).toHaveBeenCalledTimes(2)
  })

  it('confirms on the override connection the run started on', async () => {
    const store = createIdeStore('acme', 1, 'ephemeral')
    pauseNextStatement()
    const { result: hook } = renderHook(() => useQueryExecution('acme', 3, 'query', 7), {
      wrapper: wrapper(store),
    })
    await act(async () => hook.current.run('DELETE FROM widgets', undefined, 9))
    await act(async () => hook.current.confirmPending(store.getState().pendingConfirmations.query))

    expect(mocks.runQuery.mock.calls.map((call) => call[2])).toEqual([9, 9])
    expect(mocks.recordHistory).toHaveBeenLastCalledWith(
      expect.objectContaining({ status: 'ok' }),
      9,
    )
  })
})
