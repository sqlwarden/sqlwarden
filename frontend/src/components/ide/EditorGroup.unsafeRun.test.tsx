import { QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '#/lib/api/errors'
import { cancelConnectionStatement, runConnectionQuery } from '#/lib/api/query'
import type { ResultSet, Workspace } from '#/lib/api/types'
import { createTestQueryClient } from '#/test/render'
import { server } from '#/test/server'
import { EditorGroup } from './EditorGroup'
import { findGroup } from './ideLayout'
import type { SqlEditorContextMenuConfig } from './SqlEditor'
import { createEditorViewRegistry, EditorViewRegistryContext } from './useEditorViewRegistry'
import { createIdeStore, IdeStoreContext, useIde, type EditorTab } from './useIdeStore'
import { createYDocRegistry, YDocRegistryContext } from './useYDocRegistry'

vi.mock('#/lib/api/query', async (importActual) => ({
  ...(await importActual<Record<string, unknown>>()),
  cancelConnectionStatement: vi.fn(() => Promise.resolve()),
  runConnectionQuery: vi.fn(),
}))
vi.mock('./transactionState', async (importActual) => ({
  ...(await importActual<Record<string, unknown>>()),
  useRefreshTransactionState: () => () => Promise.resolve(),
  useTransactionHydration: () => undefined,
}))
vi.mock('./useHistoryRecorder', () => ({ useHistoryRecorder: () => vi.fn() }))
vi.mock('./IdeTabBar', () => ({ IdeTabBar: () => null }))
vi.mock('./object-detail/ReadOnlySqlView', () => ({
  ReadOnlySqlView: ({ value }: { value: string }) => <pre>{value}</pre>,
}))
vi.mock('./SqlEditor', () => ({
  SqlEditor: ({ contextMenu }: { contextMenu: SqlEditorContextMenuConfig }) => (
    <div>
      <button onClick={contextMenu.onRunStatement}>menu: Run Statement</button>
      <button onClick={contextMenu.onRunAll}>menu: Run All</button>
    </div>
  ),
}))

const UNSAFE = 'DELETE FROM widgets'
const workspace: Workspace = {
  id: 3,
  org_id: 1,
  owner_type: 'org',
  owner_id: 1,
  name: 'Analytics',
  environment_count: 1,
  connection_count: 2,
  created_at: '',
  updated_at: '',
}
const okResult: ResultSet = {
  columns: [],
  rows: [],
  duration_ms: 1,
  truncated: false,
  rows_returned: 0,
  bytes_returned: 0,
  transaction: { mode: 'auto', open: false, pending_statements: 0, statements: [] },
}

type User = ReturnType<typeof userEvent.setup>

const entryPoints: { name: string; start: (user: User) => Promise<void> }[] = [
  {
    name: 'toolbar Run',
    start: async (user) => user.click(screen.getByRole('button', { name: 'Run' })),
  },
  {
    name: 'toolbar Run All',
    start: async (user) => {
      await user.click(screen.getByRole('button', { name: 'More run options' }))
      await user.click(await screen.findByRole('menuitem', { name: 'Run All' }))
    },
  },
  {
    name: 'context menu Run Statement',
    start: async (user) => user.click(screen.getByRole('button', { name: 'menu: Run Statement' })),
  },
  {
    name: 'context menu Run All',
    start: async (user) => user.click(screen.getByRole('button', { name: 'menu: Run All' })),
  },
]

describe('unsafe statements started from an editor group', () => {
  let store: ReturnType<typeof createIdeStore>

  function Group() {
    const layout = useIde((s) => s.layout[workspace.id])
    const groupId = useIde((s) => s.activeGroupId[workspace.id])
    const group = layout && groupId ? findGroup(layout, groupId) : undefined
    return group ? <EditorGroup orgSlug="acme" workspace={workspace} group={group} focused /> : null
  }

  async function renderGroup() {
    const tab: EditorTab = {
      id: 'scratch:3:1',
      workspaceId: 3,
      title: 'Console 1',
      kind: 'scratch',
      content: UNSAFE,
      connectionId: 7,
      driver: 'postgres',
    }
    store.getState().openTab(tab)
    const docs = createYDocRegistry(1, `unsafe-${Math.random()}`)
    render(
      <QueryClientProvider client={createTestQueryClient()}>
        <IdeStoreContext.Provider value={store}>
          <EditorViewRegistryContext.Provider value={createEditorViewRegistry()}>
            <YDocRegistryContext.Provider value={docs}>
              <Group />
            </YDocRegistryContext.Provider>
          </EditorViewRegistryContext.Provider>
        </IdeStoreContext.Provider>
      </QueryClientProvider>,
    )
    await waitFor(() => expect(screen.getByRole('button', { name: 'Run' })).toBeEnabled())
    return tab.id
  }

  beforeEach(() => {
    vi.mocked(cancelConnectionStatement).mockClear()
    vi.mocked(runConnectionQuery)
      .mockReset()
      .mockImplementation((_org, _workspace, _connection, _session, _sql, options) =>
        options?.confirmUnsafe
          ? Promise.resolve(okResult)
          : Promise.reject(
              new ApiError('Confirm to run it anyway.', 422, {
                code: 'unsafe_query_confirmation_required',
                details: [],
              }),
            ),
      )
    store = createIdeStore('acme', 1, 'ephemeral')
    store.setState({ sessions: { 7: 'session-7', 8: 'session-8' } })
    const page = (items: unknown[]) =>
      HttpResponse.json({ items, page: 1, page_size: 100, total: items.length })
    const connection = (id: number, name: string) => ({
      id,
      workspace_id: 3,
      environment_id: 2,
      name,
      driver: 'postgres',
      access_mode: 'open',
      created_at: '',
      updated_at: '',
    })
    server.use(
      http.get('/api/v1/orgs/acme/workspaces/3/environments', () => page([])),
      http.get('/api/v1/orgs/acme/workspaces/3/connections', () =>
        page([connection(7, 'primary'), connection(8, 'replica')]),
      ),
      http.get('/api/v1/engines/postgres', () =>
        HttpResponse.json({
          id: 'postgres',
          display_name: 'PostgreSQL',
          dialect: 'postgres',
          capabilities: {},
        }),
      ),
    )
  })

  it.each(entryPoints)('$name: Run Anyway runs the paused statement', async ({ start }) => {
    const tabId = await renderGroup()
    const user = userEvent.setup()

    await start(user)
    await user.click(await screen.findByRole('button', { name: 'Run Anyway' }))

    await waitFor(() =>
      expect(store.getState().resultRuns[tabId][0].results[0]).toMatchObject({ status: 'ok' }),
    )
    expect(runConnectionQuery).toHaveBeenCalledTimes(2)
    expect(store.getState().resultRuns[tabId]).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'Run Anyway' })).not.toBeInTheDocument()
  })

  it.each(entryPoints)('$name: Cancel in the warning runs nothing', async ({ start }) => {
    const tabId = await renderGroup()
    const user = userEvent.setup()

    await start(user)
    await screen.findByRole('button', { name: 'Run Anyway' })
    await user.click(screen.getByRole('button', { name: 'Cancel' }))

    expect(store.getState().resultRuns[tabId][0].results[0]).toMatchObject({ status: 'skipped' })
    expect(runConnectionQuery).toHaveBeenCalledTimes(1)
  })

  it.each(entryPoints)(
    '$name: a confirmed statement stays on its original connection',
    async ({ start }) => {
      const tabId = await renderGroup()
      const user = userEvent.setup()

      await start(user)
      await screen.findByRole('button', { name: 'Run Anyway' })
      act(() => {
        store.getState().setTabConnection(tabId, 8, 'postgres')
      })
      await user.click(screen.getByRole('button', { name: 'Run Anyway' }))

      await waitFor(() => expect(runConnectionQuery).toHaveBeenCalledTimes(2))
      expect(runConnectionQuery).toHaveBeenLastCalledWith(
        'acme',
        3,
        7,
        'session-7',
        UNSAFE,
        expect.objectContaining({ confirmUnsafe: true }),
      )
    },
  )

  it.each(entryPoints)(
    '$name: toolbar Cancel stops the running statement on its connection',
    async ({ start }) => {
      vi.mocked(runConnectionQuery).mockImplementation(
        (_org, _workspace, _connection, _session, _sql, options) =>
          new Promise((_, reject) => {
            options?.signal?.addEventListener('abort', () =>
              reject(Object.assign(new Error('Cancelled'), { name: 'AbortError' })),
            )
          }),
      )
      const tabId = await renderGroup()
      const user = userEvent.setup()

      await start(user)
      act(() => {
        store.getState().setTabConnection(tabId, 8, 'postgres')
      })
      await user.click(await screen.findByRole('button', { name: 'Cancel' }))

      await waitFor(() =>
        expect(store.getState().resultRuns[tabId][0].results[0]).toMatchObject({
          status: 'cancelled',
        }),
      )
      expect(cancelConnectionStatement).toHaveBeenCalledTimes(1)
      expect(cancelConnectionStatement).toHaveBeenCalledWith('acme', 3, 7, 'session-7')
    },
  )
})
