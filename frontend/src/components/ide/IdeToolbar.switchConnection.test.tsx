import { QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { toast } from 'sonner'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Workspace } from '#/lib/api/types'
import { connectionFixture } from '#/test/fixtures'
import { createTestQueryClient } from '#/test/render'
import { server } from '#/test/server'
import { IdeToolbar } from './IdeToolbar'
import { OtherWindowTabsContext, type WindowTab } from './otherWindows'
import { createEditorViewRegistry, EditorViewRegistryContext } from './useEditorViewRegistry'
import { createYDocRegistry, YDocRegistryContext } from './useYDocRegistry'
import { createIdeStore, IdeStoreContext } from './useIdeStore'

vi.mock('sonner', () => ({ toast: { error: vi.fn(), info: vi.fn() } }))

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

const BILLING = 7
const WAREHOUSE = 8
const base = '/api/v1/orgs/acme/workspaces/3'
const status = (open: boolean) => ({
  mode: 'manual',
  open,
  pending_statements: open ? 1 : 0,
  statements: [],
})

describe('switching the connection of an editor tab with an open transaction', () => {
  let calls: string[]
  let serverOpen: boolean

  beforeEach(() => {
    vi.clearAllMocks()
    calls = []
    server.use(
      http.get(`${base}/environments`, () =>
        HttpResponse.json({
          items: [{ id: 4, workspace_id: 3, name: 'Default', created_at: '', updated_at: '' }],
          page: 1,
          page_size: 100,
          total: 1,
        }),
      ),
      http.get(`${base}/connections`, () =>
        HttpResponse.json({
          items: [
            connectionFixture({ id: BILLING, name: 'Billing primary' }),
            connectionFixture({ id: WAREHOUSE, name: 'Warehouse' }),
          ],
          page: 1,
          page_size: 100,
          total: 2,
        }),
      ),
      http.get('/api/v1/engines/postgres', () =>
        HttpResponse.json({ id: 'postgres', display_name: 'PostgreSQL', capabilities: {} }),
      ),
      http.get(`${base}/connections/7/transaction`, () => HttpResponse.json(status(serverOpen))),
      http.post(`${base}/connections/7/transaction/:action`, ({ params }) => {
        calls.push(String(params.action))
        serverOpen = false
        return HttpResponse.json(status(false))
      }),
    )
  })

  function setup({ open = true, otherTab = false, otherWindowTabs = [] as WindowTab[] } = {}) {
    serverOpen = open
    const store = createIdeStore('acme', 1, 'ephemeral')
    if (otherTab) store.getState().openConsole(workspace, [], BILLING, 'postgres')
    store.getState().openConsole(workspace, [], BILLING, 'postgres')
    store.getState().setSession(BILLING, 'session-7')
    store.getState().setTransactionState(BILLING, {
      mode: 'manual',
      open,
      pendingStatements: open ? 1 : 0,
      statements: [],
    })
    const tabId = store.getState().tabs.at(-1)!.id
    render(
      <QueryClientProvider client={createTestQueryClient()}>
        <IdeStoreContext.Provider value={store}>
          <OtherWindowTabsContext.Provider value={() => Promise.resolve(otherWindowTabs)}>
            <EditorViewRegistryContext.Provider value={createEditorViewRegistry()}>
              <YDocRegistryContext.Provider value={createYDocRegistry(1, 'acme')}>
                <IdeToolbar
                  orgSlug="acme"
                  workspace={workspace}
                  groupId={store.getState().activeGroupId[3]}
                />
              </YDocRegistryContext.Provider>
            </EditorViewRegistryContext.Provider>
          </OtherWindowTabsContext.Provider>
        </IdeStoreContext.Provider>
      </QueryClientProvider>,
    )
    const user = userEvent.setup()
    return {
      connection: () => store.getState().tabs.find((tab) => tab.id === tabId)?.connectionId,
      switchTo: async (name: string) => {
        const selector = await screen.findByRole('combobox', { name: 'Select connection' })
        await waitFor(() => expect(selector).toHaveTextContent('Billing primary'))
        await user.click(selector)
        await user.click(await screen.findByRole('option', { name: new RegExp(name) }))
      },
      choose: async (name: string) =>
        user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name })),
    }
  }

  it.each([
    ['Commit', 'commit'],
    ['Roll back', 'rollback'],
  ])('switches after %s', async (choice, action) => {
    const ui = setup()
    await ui.switchTo('Warehouse')
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent(/switching the connection/i)
    expect(dialog).toHaveTextContent(/last editor tab on Billing primary/)
    expect(dialog).not.toHaveTextContent(/clos/i)
    expect(ui.connection()).toBe(BILLING)
    await ui.choose(choice)
    await waitFor(() => expect(ui.connection()).toBe(WAREHOUSE))
    expect(calls).toEqual([action])
  })

  it('stays on the connection after Cancel', async () => {
    const ui = setup()
    await ui.switchTo('Warehouse')
    await ui.choose('Cancel')
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    expect(ui.connection()).toBe(BILLING)
    expect(calls).toEqual([])
  })

  it('stays on the connection when the commit fails', async () => {
    server.use(
      http.post(`${base}/connections/7/transaction/commit`, () =>
        HttpResponse.json({ error: { code: 'http_422', message: 'duplicate' } }, { status: 422 }),
      ),
    )
    const ui = setup()
    await ui.switchTo('Warehouse')
    await ui.choose('Commit')
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('duplicate'))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    expect(ui.connection()).toBe(BILLING)
  })

  it.each([
    ['no transaction is open', { open: false }],
    ['another tab uses the connection', { otherTab: true }],
    [
      'another window has the same console, which keeps its connection there',
      { otherWindowTabs: [{ id: 'scratch:3:1', connectionId: BILLING }] },
    ],
  ])('switches without a question when %s', async (_name, options) => {
    const ui = setup(options)
    await ui.switchTo('Warehouse')
    await waitFor(() => expect(ui.connection()).toBe(WAREHOUSE))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(calls).toEqual([])
  })

  it('does not ask when the same connection is chosen again', async () => {
    const ui = setup()
    await ui.switchTo('Billing primary')
    await waitFor(() => expect(screen.queryByRole('option')).not.toBeInTheDocument())
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(ui.connection()).toBe(BILLING)
  })
})
