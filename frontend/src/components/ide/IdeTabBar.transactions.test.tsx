import { QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { toast } from 'sonner'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ContextMenuProvider } from '#/components/ui/context-menu'
import type { Workspace } from '#/lib/api/types'
import { createTestQueryClient } from '#/test/render'
import { server } from '#/test/server'
import type { GroupNode } from './ideLayout'
import { IdeTabBar } from './IdeTabBar'
import { OtherWindowTabsContext, type WindowTab } from './otherWindows'
import { createIdeStore, IdeStoreContext, useIde, type EditorTab } from './useIdeStore'

vi.mock('sonner', () => ({ toast: { error: vi.fn(), info: vi.fn() } }))

const workspace: Workspace = {
  id: 3,
  org_id: 1,
  owner_type: 'org',
  owner_id: 1,
  name: 'Analytics',
  environment_count: 0,
  connection_count: 0,
  created_at: '',
  updated_at: '',
}

function consoleTab(number: number, connectionId: number): EditorTab {
  return {
    id: `scratch:3:${number}`,
    workspaceId: 3,
    title: `Console ${number}`,
    kind: 'scratch',
    content: '',
    connectionId,
  }
}

const fileTab: EditorTab = {
  id: 'file:9',
  workspaceId: 3,
  title: 'prices.sql',
  kind: 'file',
  fileId: 9,
  content: '',
  connectionId: 42,
}

const closedTransaction = { mode: 'manual', open: false, pending_statements: 0, statements: [] }

describe('closing editor tabs with an open transaction', () => {
  let calls: string[]

  beforeEach(() => {
    vi.clearAllMocks()
    calls = []
    server.use(
      http.post('/api/v1/orgs/acme/workspaces/3/connections/:id/transaction/:action', (info) => {
        calls.push(`${String(info.params.action)} ${String(info.params.id)}`)
        return HttpResponse.json(closedTransaction)
      }),
    )
  })

  function setup(tabs: EditorTab[], openOn: number[], otherWindowTabs: WindowTab[] = []) {
    const store = createIdeStore('acme', 1, 'ephemeral')
    const connectionIds = tabs.flatMap((tab) => tab.connectionId ?? [])
    store.setState({
      tabs,
      layout: {
        3: { type: 'group', id: 'main', tabIds: tabs.map((t) => t.id), activeTabId: tabs[0].id },
      },
      activeGroupId: { 3: 'main' },
      sessions: Object.fromEntries(connectionIds.map((id) => [id, `session-${id}`])),
      transactions: Object.fromEntries(
        connectionIds.map((id) => [
          id,
          { mode: 'manual', open: openOn.includes(id), pendingStatements: 1, statements: [] },
        ]),
      ),
    })
    function Harness() {
      const group = useIde((state) => state.layout[3]) as GroupNode
      return (
        <ContextMenuProvider>
          <IdeTabBar orgSlug="acme" workspace={workspace} group={group} focused onFocus={vi.fn()} />
        </ContextMenuProvider>
      )
    }
    render(
      <QueryClientProvider client={createTestQueryClient()}>
        <IdeStoreContext.Provider value={store}>
          <OtherWindowTabsContext.Provider value={() => Promise.resolve(otherWindowTabs)}>
            <Harness />
          </OtherWindowTabsContext.Provider>
        </IdeStoreContext.Provider>
      </QueryClientProvider>,
    )
    const user = userEvent.setup()
    return {
      store,
      openIds: () => store.getState().tabs.map((tab) => tab.id),
      close: (title: string) => user.click(screen.getByRole('button', { name: `Close ${title}` })),
      closeAll: async (title: string) => {
        await user.pointer({
          keys: '[MouseRight]',
          target: screen.getByRole('tab', { name: new RegExp(title) }),
        })
        await user.click(await screen.findByRole('menuitem', { name: 'Close all' }))
      },
      choose: async (name: string) =>
        user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name })),
    }
  }

  it.each([
    ['Commit', 'commit 42'],
    ['Roll back', 'rollback 42'],
  ])('%s ends the transaction and then closes the last tab', async (choice, call) => {
    const ui = setup([fileTab], [42])
    await ui.close('prices.sql')
    expect(ui.openIds()).toEqual(['file:9'])
    await ui.choose(choice)
    await waitFor(() => expect(ui.openIds()).toEqual([]))
    expect(calls).toEqual([call])
  })

  it('keeps the tab and the transaction on Cancel', async () => {
    const ui = setup([consoleTab(1, 42)], [42])
    await ui.close('Console 1')
    await ui.choose('Cancel')
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    expect(ui.openIds()).toEqual(['scratch:3:1'])
    expect(calls).toEqual([])
  })

  it('keeps the tab and shows the error when the commit fails', async () => {
    server.use(
      http.post('/api/v1/orgs/acme/workspaces/3/connections/42/transaction/commit', () =>
        HttpResponse.json(
          { error: { code: 'http_422', message: 'duplicate key value' } },
          { status: 422 },
        ),
      ),
      http.get('/api/v1/orgs/acme/workspaces/3/connections/42/transaction', () =>
        HttpResponse.json(closedTransaction),
      ),
    )
    const ui = setup([consoleTab(1, 42)], [42])
    await ui.close('Console 1')
    await ui.choose('Commit')
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('duplicate key value'))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    expect(ui.openIds()).toEqual(['scratch:3:1'])
  })

  it('closes without a question while another tab uses the connection', async () => {
    const ui = setup([consoleTab(1, 42), fileTab], [42])
    await ui.close('Console 1')
    expect(ui.openIds()).toEqual(['file:9'])
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  })

  it('closes without a question in manual commit mode without a transaction', async () => {
    const ui = setup([consoleTab(1, 42)], [])
    await ui.close('Console 1')
    expect(ui.openIds()).toEqual([])
  })

  it('asks once per connection when several tabs close', async () => {
    const ui = setup([consoleTab(1, 42), consoleTab(2, 42), consoleTab(3, 50)], [42, 50])
    await ui.closeAll('Console 1')
    await ui.choose('Commit')
    await waitFor(() => expect(calls).toEqual(['commit 42']))
    await ui.choose('Roll back')
    await waitFor(() => expect(ui.openIds()).toEqual([]))
    expect(calls).toEqual(['commit 42', 'rollback 50'])
  })

  it('keeps only the tabs of the connection that was cancelled', async () => {
    const ui = setup([consoleTab(1, 42), consoleTab(2, 42), consoleTab(3, 8)], [42])
    await ui.closeAll('Console 1')
    await ui.choose('Cancel')
    await waitFor(() => expect(ui.openIds()).toEqual(['scratch:3:1', 'scratch:3:2']))
  })

  it('closes without a question when another window has a tab on the connection', async () => {
    const ui = setup([fileTab], [42], [{ id: 'file:9', connectionId: 42 }])
    await ui.close('prices.sql')
    await waitFor(() => expect(ui.openIds()).toEqual([]))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  })

  it('asks when the only tab in another window is the same console, which closes too', async () => {
    const ui = setup([consoleTab(1, 42)], [42], [{ id: 'scratch:3:1', connectionId: 42 }])
    await ui.close('Console 1')
    expect(await screen.findByRole('alertdialog')).toBeInTheDocument()
    expect(ui.openIds()).toEqual(['scratch:3:1'])
  })
})
