import type { PropsWithChildren } from 'react'
import { QueryClientProvider, type QueryClient } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import type { EditorView } from '@codemirror/view'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '#/lib/api/errors'
import { cancelConnectionStatement, runConnectionQuery } from '#/lib/api/query'
import { queryKeys } from '#/lib/api/query-keys'
import type { Connection, EngineView, Workspace } from '#/lib/api/types'
import { createTestQueryClient } from '#/test/render'
import { createEditorViewRegistry, EditorViewRegistryContext } from './useEditorViewRegistry'
import { createIdeStore, IdeStoreContext, type EditorTab } from './useIdeStore'
import * as useQueryExecutionModule from './useQueryExecution'
import * as useRunAllStatementsModule from './useRunAllStatements'
import { createQueryRunRegistry, QueryRunRegistryContext } from './useQueryRunRegistry'
import { createYDocRegistry, YDocRegistryContext } from './useYDocRegistry'
import { resolveEditorSql, useToolbarQueryAction } from './useToolbarQueryAction'

const mocks = vi.hoisted(() => ({
  run: vi.fn(() => Promise.resolve()),
  warning: vi.fn(),
  connect: vi.fn(),
  sessions: {} as Record<number, string>,
}))
vi.mock('#/lib/api/query', () => ({
  cancelConnectionStatement: vi.fn().mockResolvedValue(undefined),
  runConnectionQuery: vi.fn(),
}))
vi.mock('./useHistoryRecorder', () => ({ useHistoryRecorder: () => vi.fn() }))
vi.mock('./transactionState', () => ({ useRefreshTransactionState: () => vi.fn() }))
vi.mock('./useConnectionActions', () => ({
  useConnectionActions: () => ({ connect: mocks.connect, sessions: mocks.sessions }),
}))
vi.mock('sonner', () => ({ toast: { warning: mocks.warning } }))

const workspace: Workspace = {
  id: 3,
  org_id: 1,
  owner_type: 'org',
  owner_id: 1,
  name: 'Analytics',
  environment_count: 0,
  connection_count: 1,
  created_at: '',
  updated_at: '',
}
const connection: Connection = {
  id: 7,
  workspace_id: 3,
  environment_id: 1,
  name: 'warehouse',
  driver: 'postgres',
  access_mode: 'open',
  show_system_schemas: false,
  show_all_databases: false,
  needs_reentry: false,
  created_at: '',
  updated_at: '',
}
const tab: EditorTab = {
  id: 'scratch:1',
  workspaceId: 3,
  title: 'Console',
  kind: 'scratch',
  content: 'select 1;\nselect 2;',
}

describe('resolveEditorSql', () => {
  it('prefers explicit editor selection and otherwise resolves the statement at the cursor', () => {
    const views = createEditorViewRegistry()
    const docs = createYDocRegistry(1, 'test-resolve')
    const selectedView = {
      state: {
        selection: { main: { from: 0, to: 8, head: 8 } },
        sliceDoc: () => 'select 1',
        doc: { toString: () => tab.content },
      },
    } as unknown as EditorView
    views.register('group-1:scratch:1', selectedView)
    expect(
      resolveEditorSql({
        activeGroupId: 'group-1',
        tab,
        viewRegistry: views,
        documentRegistry: docs,
      }),
    ).toBe('select 1')

    views.register('group-1:scratch:1', {
      state: {
        selection: { main: { from: 10, to: 10, head: 15 } },
        sliceDoc: () => '',
        doc: { toString: () => tab.content },
      },
    } as unknown as EditorView)
    expect(
      resolveEditorSql({
        activeGroupId: 'group-1',
        tab,
        viewRegistry: views,
        documentRegistry: docs,
      }),
    ).toBe('select 2;')
    docs.disposeAll()
  })

  it('falls back to the live Y document before the debounced tab snapshot', () => {
    const views = createEditorViewRegistry()
    const docs = createYDocRegistry(1, 'test-doc')
    docs.getOrCreate(tab.id, 'select 42')
    expect(resolveEditorSql({ tab, viewRegistry: views, documentRegistry: docs })).toBe('select 42')
    docs.disposeAll()
  })
})

describe('useToolbarQueryAction', () => {
  let store: ReturnType<typeof createIdeStore>
  let views: ReturnType<typeof createEditorViewRegistry>
  let docs: ReturnType<typeof createYDocRegistry>
  let queryClient: QueryClient

  beforeEach(() => {
    vi.clearAllMocks()
    vi.spyOn(useQueryExecutionModule, 'useQueryExecution').mockReturnValue({
      cancel: vi.fn(),
      confirmAt: vi.fn(),
      isRunning: false,
      run: mocks.run,
    })
    vi.spyOn(useRunAllStatementsModule, 'useRunAllStatements').mockReturnValue({
      cancel: vi.fn(),
      confirmAt: vi.fn(),
      isRunning: false,
      runAll: vi.fn(),
    })
    store = createIdeStore('acme', 1, 'ephemeral')
    store.getState().setMaximizedPane('editor')
    // Run/Explain require a live session; give the fixture connection one so
    // existing "runs the query" tests aren't blocked by the disconnected-run
    // CTA (covered separately below).
    mocks.sessions = { [connection.id]: 'session-7' }
    views = createEditorViewRegistry()
    docs = createYDocRegistry(1, `toolbar-${Math.random()}`)
    queryClient = createTestQueryClient()
    queryClient.setQueryData<EngineView>(queryKeys.engine('postgres'), {
      id: 'postgres',
      display_name: 'PostgreSQL',
      dialect: 'postgres',
      capabilities: {},
      explain: { supports_analyze: true },
    })
  })

  function wrapper({ children }: PropsWithChildren) {
    return (
      <QueryClientProvider client={queryClient}>
        <IdeStoreContext.Provider value={store}>
          <EditorViewRegistryContext.Provider value={views}>
            <YDocRegistryContext.Provider value={docs}>{children}</YDocRegistryContext.Provider>
          </EditorViewRegistryContext.Provider>
        </IdeStoreContext.Provider>
      </QueryClientProvider>
    )
  }

  it.each([
    { mode: 'Run', resume: false },
    { mode: 'Run All', resume: false },
    { mode: 'Run', resume: true },
    { mode: 'Run All', resume: true },
  ])('cancels $mode exactly once (resumed: $resume)', async ({ mode, resume }) => {
    vi.mocked(useQueryExecutionModule.useQueryExecution).mockRestore()
    vi.mocked(useRunAllStatementsModule.useRunAllStatements).mockRestore()
    store.setState({ sessions: mocks.sessions })
    const { result } = renderHook(
      () =>
        useToolbarQueryAction({
          orgSlug: 'acme',
          workspace,
          activeTab: tab,
          activeConnection: connection,
          hasConnections: true,
        }),
      { wrapper },
    )
    const start = () =>
      mode === 'Run'
        ? result.current.run('delete from widgets')
        : result.current.runAll(['delete from widgets', 'select 1'])
    if (resume) {
      vi.mocked(runConnectionQuery).mockRejectedValueOnce(
        new ApiError('Confirm', 422, { code: 'unsafe_query_confirmation_required', details: [] }),
      )
      await act(start)
    }
    act(() => result.current.cancel())
    expect(cancelConnectionStatement).not.toHaveBeenCalled()

    vi.mocked(runConnectionQuery).mockImplementationOnce(
      (_org, _workspace, _connection, _session, _sql, options) =>
        new Promise((_, reject) => {
          options?.signal?.addEventListener('abort', () =>
            reject(new DOMException('Cancelled', 'AbortError')),
          )
        }),
    )
    let pending: Promise<void>
    act(() => {
      pending = resume ? result.current.confirmAt(0) : start()
    })
    const signal = vi.mocked(runConnectionQuery).mock.lastCall?.[5]?.signal
    expect(signal?.aborted).toBe(false)
    act(() => result.current.cancel())
    expect(signal?.aborted).toBe(true)
    expect(cancelConnectionStatement).toHaveBeenCalledTimes(1)
    expect(cancelConnectionStatement).toHaveBeenCalledWith('acme', 3, 7, 'session-7')
    act(() => result.current.cancel())
    await act(async () => pending)
    expect(cancelConnectionStatement).toHaveBeenCalledTimes(1)
  })

  it('runs the current SQL from the keyboard shortcut and restores the results pane', async () => {
    const { unmount } = renderHook(
      () =>
        useToolbarQueryAction({
          orgSlug: 'acme',
          workspace,
          activeTab: tab,
          activeConnection: connection,
          hasConnections: true,
        }),
      { wrapper },
    )

    act(() =>
      window.dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, bubbles: true }),
      ),
    )

    await waitFor(() => expect(mocks.run).toHaveBeenCalledWith(tab.content))
    expect(store.getState().maximizedPane).toBeNull()
    unmount()
    docs.disposeAll()
  })

  it('run uses sqlOverride instead of re-resolving from the editor when given', async () => {
    const { result } = renderHook(
      () =>
        useToolbarQueryAction({
          orgSlug: 'acme',
          workspace,
          activeTab: { ...tab, content: 'select 1' },
          activeConnection: connection,
          hasConnections: true,
        }),
      { wrapper },
    )

    await act(() => result.current.run('select 2'))

    expect(mocks.run).toHaveBeenCalledWith('select 2')
  })

  it('explains a missing selection or an empty workspace connection list', async () => {
    const first = renderHook(
      () =>
        useToolbarQueryAction({
          orgSlug: 'acme',
          workspace,
          activeTab: tab,
          hasConnections: true,
        }),
      { wrapper },
    )
    await act(() => first.result.current.run())
    expect(mocks.warning).toHaveBeenCalledWith('Select a connection to run this query.')
    first.unmount()

    const second = renderHook(
      () =>
        useToolbarQueryAction({
          orgSlug: 'acme',
          workspace,
          activeTab: tab,
          hasConnections: false,
        }),
      { wrapper },
    )
    await act(() => second.result.current.run())
    expect(mocks.warning).toHaveBeenCalledWith(
      'No connection available. Add a connection to run queries.',
    )
    second.unmount()
    docs.disposeAll()
  })

  it('sends the plain explain mode and lets the backend wrap the statement', async () => {
    const { result } = renderHook(
      () =>
        useToolbarQueryAction({
          orgSlug: 'acme',
          workspace,
          activeTab: { ...tab, content: 'select 1' },
          activeConnection: connection,
          hasConnections: true,
        }),
      { wrapper },
    )

    await act(() => result.current.explain(false))

    expect(mocks.run).toHaveBeenCalledWith('select 1', 'plain')
  })

  it('sends the analyze explain mode when analyze is true and the engine supports it', async () => {
    const { result } = renderHook(
      () =>
        useToolbarQueryAction({
          orgSlug: 'acme',
          workspace,
          activeTab: { ...tab, content: 'select 1' },
          activeConnection: connection,
          hasConnections: true,
        }),
      { wrapper },
    )

    await act(() => result.current.explain(true))

    expect(mocks.run).toHaveBeenCalledWith('select 1', 'analyze')
  })

  it('refuses to analyze when the engine does not support EXPLAIN ANALYZE', async () => {
    queryClient.setQueryData<EngineView>(queryKeys.engine('postgres'), {
      id: 'postgres',
      display_name: 'PostgreSQL',
      dialect: 'postgres',
      capabilities: {},
      explain: { supports_analyze: false },
    })
    const { result } = renderHook(
      () =>
        useToolbarQueryAction({
          orgSlug: 'acme',
          workspace,
          activeTab: { ...tab, content: 'select 1' },
          activeConnection: connection,
          hasConnections: true,
        }),
      { wrapper },
    )

    await act(() => result.current.explain(true))

    expect(mocks.run).not.toHaveBeenCalled()
    expect(mocks.warning).toHaveBeenCalledWith('This connection does not support EXPLAIN ANALYZE.')
  })

  it('uses sqlOverride instead of re-resolving from the editor when given', async () => {
    const { result } = renderHook(
      () =>
        useToolbarQueryAction({
          orgSlug: 'acme',
          workspace,
          activeTab: { ...tab, content: 'select 1' },
          activeConnection: connection,
          hasConnections: true,
        }),
      { wrapper },
    )

    await act(() => result.current.explain(false, 'select 2'))

    expect(mocks.run).toHaveBeenCalledWith('select 2', 'plain')
  })

  it('does nothing without an active connection', async () => {
    const { result } = renderHook(
      () =>
        useToolbarQueryAction({
          orgSlug: 'acme',
          workspace,
          activeTab: { ...tab, content: 'select 1' },
          hasConnections: false,
        }),
      { wrapper },
    )

    await act(() => result.current.explain(false))

    expect(mocks.run).not.toHaveBeenCalled()
    expect(mocks.warning).toHaveBeenCalled()
  })

  describe('disconnected-run CTA', () => {
    beforeEach(() => {
      mocks.sessions = {}
    })

    it('blocks run and surfaces a connect CTA when the connection has no session', async () => {
      const { result } = renderHook(
        () =>
          useToolbarQueryAction({
            orgSlug: 'acme',
            workspace,
            activeTab: tab,
            activeConnection: connection,
            hasConnections: true,
          }),
        { wrapper },
      )

      await act(() => result.current.run())

      expect(mocks.run).not.toHaveBeenCalled()
      expect(mocks.warning).toHaveBeenCalledWith(
        'Not connected to warehouse.',
        expect.objectContaining({ action: expect.objectContaining({ label: 'Connect' }) }),
      )
    })

    it('connects without opening a new console when the CTA action is clicked', async () => {
      const { result } = renderHook(
        () =>
          useToolbarQueryAction({
            orgSlug: 'acme',
            workspace,
            activeTab: tab,
            activeConnection: connection,
            hasConnections: true,
          }),
        { wrapper },
      )

      await act(() => result.current.run())
      const [, options] = mocks.warning.mock.calls[0]
      options.action.onClick()

      expect(mocks.connect).toHaveBeenCalledWith(connection, { openConsole: false })
    })

    it('blocks runAll and explain the same way', async () => {
      const { result } = renderHook(
        () =>
          useToolbarQueryAction({
            orgSlug: 'acme',
            workspace,
            activeTab: tab,
            activeConnection: connection,
            hasConnections: true,
          }),
        { wrapper },
      )

      await act(() => result.current.runAll(['select 1']))
      await act(() => result.current.explain(false))

      expect(mocks.run).not.toHaveBeenCalled()
      expect(mocks.warning).toHaveBeenCalledTimes(2)
    })
  })

  describe('registered tab runner', () => {
    const otherConnection: Connection = { ...connection, id: 9, name: 'staging' }

    function renderWithRegistry() {
      const registry = createQueryRunRegistry()
      const registryWrapper = ({ children }: PropsWithChildren) =>
        wrapper({
          children: (
            <QueryRunRegistryContext.Provider value={registry}>
              {children}
            </QueryRunRegistryContext.Provider>
          ),
        })
      renderHook(
        () =>
          useToolbarQueryAction({
            orgSlug: 'acme',
            workspace,
            activeTab: tab,
            activeConnection: connection,
            hasConnections: true,
          }),
        { wrapper: registryWrapper },
      )
      return registry
    }

    beforeEach(() => {
      mocks.sessions = {}
      mocks.run.mockClear()
      mocks.warning.mockClear()
    })

    it('prompts to connect instead of running when the target connection has no session', async () => {
      const registry = renderWithRegistry()

      await act(() => registry.get(tab.id)!(otherConnection, 'select 1'))

      expect(mocks.run).not.toHaveBeenCalled()
      expect(mocks.connect).not.toHaveBeenCalled()
      expect(mocks.warning).toHaveBeenCalledWith(
        'Not connected to staging.',
        expect.objectContaining({ action: expect.objectContaining({ label: 'Connect' }) }),
      )
    })

    it('runs on the target connection when it has a session', async () => {
      mocks.sessions = { 9: 'session-9' }
      const registry = renderWithRegistry()

      await act(() => registry.get(tab.id)!(otherConnection, 'select 1'))

      expect(mocks.run).toHaveBeenCalledWith('select 1', undefined, 9)
      expect(mocks.warning).not.toHaveBeenCalled()
    })
  })
})
