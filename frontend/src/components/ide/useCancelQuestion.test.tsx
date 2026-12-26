import { QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor, within } from '@testing-library/react'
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
import { IdeToolbar } from './IdeToolbar'
import { ResultsArea } from './ResultsArea'
import { createStoreSync } from './storeSync'
import { createEditorViewRegistry, EditorViewRegistryContext } from './useEditorViewRegistry'
import { createIdeStore, IdeStoreContext, useIde, type EditorTab } from './useIdeStore'
import { createQueryRunRegistry, QueryRunRegistryContext } from './useQueryRunRegistry'
import { createYDocRegistry, YDocRegistryContext } from './useYDocRegistry'

vi.mock('sonner', () => ({ toast: { error: vi.fn(), info: vi.fn(), warning: vi.fn() } }))
vi.mock('./object-detail/ReadOnlySqlView', () => ({
  ReadOnlySqlView: ({ value }: { value: string }) => <pre>{value}</pre>,
}))

const base = '/api/v1/orgs/acme/workspaces/3'
const oracle = `${base}/connections/7`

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

function fileTab(id: number, title: string, content = 'SELECT report'): EditorTab {
  return {
    id: `file:${id}`,
    workspaceId: 3,
    title,
    kind: 'file',
    fileId: id,
    content,
    connectionId: 7,
    driver: 'oracle',
  }
}

const uncommitted = {
  mode: 'manual',
  open: true,
  pending_statements: 3,
  statements: [],
  cancel_discards_changes: true,
}
const kept = { ...uncommitted, cancel_discards_changes: undefined }

function rows(transaction: object) {
  return {
    columns: [],
    rows: [],
    duration_ms: 1,
    truncated: false,
    rows_returned: 0,
    bytes_returned: 0,
    exhausted: true,
    transaction,
  }
}

function cancelled(code: string, details?: object) {
  return HttpResponse.json({ error: { code, message: 'Cancelled.', details } }, { status: 499 })
}

const sessionClosed = () =>
  cancelled('query_cancel_unconfirmed', { session_closed: true, transaction_rolled_back: true })

describe('cancelling a query', () => {
  /** The queries sent, each with a function that answers it. */
  let queries: { sql: string; answer: (response: Response) => void }[]
  let cancels: number

  beforeEach(() => {
    vi.clearAllMocks()
    queries = []
    cancels = 0
    server.use(
      http.get(`${base}/environments`, () =>
        HttpResponse.json({ items: [], page: 1, page_size: 100, total: 0 }),
      ),
      http.get(`${base}/connections`, () =>
        HttpResponse.json({
          items: [{ id: 7, workspace_id: 3, name: 'Billing', driver: 'oracle' }],
          page: 1,
          page_size: 100,
          total: 1,
        }),
      ),
      http.get('/api/v1/engines/:id', () =>
        HttpResponse.json({ id: 'oracle', display_name: 'Oracle', capabilities: {} }),
      ),
      http.get(`${oracle}/transaction`, () => HttpResponse.json(transactionOnServer)),
      http.post(`${oracle}/query`, async ({ request }) => {
        const { sql } = (await request.json()) as { sql: string }
        return new Promise<Response>((answer) => queries.push({ sql, answer }))
      }),
      http.post(`${oracle}/history`, () => new HttpResponse(null, { status: 204 })),
      http.post(`${oracle}/session/cancel`, () => {
        cancels++
        return new HttpResponse(null, { status: 204 })
      }),
    )
  })

  let transactionOnServer: object

  function setup(
    transaction: object,
    tabs = [fileTab(1, 'report.sql'), fileTab(2, 'prices.sql', '')],
  ) {
    transactionOnServer = transaction
    const store = createIdeStore('acme', 1, 'ephemeral')
    store.setState({
      activeWorkspaceId: 3,
      tabs,
      layout: {
        3: { type: 'group', id: 'main', tabIds: tabs.map((t) => t.id), activeTabId: tabs[0].id },
      },
      activeGroupId: { 3: 'main' },
      sessions: { 7: 'session-7' },
    })
    function Harness() {
      const group = useIde((state) => state.layout[3]) as GroupNode
      return (
        <ContextMenuProvider>
          <IdeTabBar orgSlug="acme" workspace={workspace} group={group} focused onFocus={vi.fn()} />
          <IdeToolbar orgSlug="acme" workspace={workspace} groupId="main" />
          <ResultsArea orgSlug="acme" workspace={workspace} />
        </ContextMenuProvider>
      )
    }
    render(
      <QueryClientProvider client={createTestQueryClient()}>
        <IdeStoreContext.Provider value={store}>
          <YDocRegistryContext.Provider value={createYDocRegistry(1, 'acme')}>
            <EditorViewRegistryContext.Provider value={createEditorViewRegistry()}>
              <QueryRunRegistryContext.Provider value={createQueryRunRegistry()}>
                <Harness />
              </QueryRunRegistryContext.Provider>
            </EditorViewRegistryContext.Provider>
          </YDocRegistryContext.Provider>
        </IdeStoreContext.Provider>
      </QueryClientProvider>,
    )
    const user = userEvent.setup()
    const ui = {
      store,
      user,
      openIds: () => store.getState().tabs.map((tab) => tab.id),
      run: async () => {
        await waitFor(() => expect(store.getState().transactions[7]?.open).toBe(true))
        await waitFor(() => expect(screen.getByRole('button', { name: 'Run' })).toBeEnabled())
        await user.click(screen.getByRole('button', { name: 'Run' }))
        await waitFor(() => expect(queries).toHaveLength(1))
      },
      cancel: () => user.click(screen.getByRole('button', { name: 'Cancel' })),
      question: () => screen.findByRole('alertdialog'),
      choose: async (name: string) =>
        user.click(within(await ui.question()).getByRole('button', { name })),
      answer: (index: number, response: Response) =>
        act(async () => {
          queries[index].answer(response)
        }),
    }
    return ui
  }

  const noQuestion = () =>
    waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())

  it('asks first when the cancel can cost uncommitted changes', async () => {
    const ui = setup(uncommitted)
    await ui.run()
    await ui.cancel()

    const question = await ui.question()
    expect(question).toHaveAccessibleName('Cancel and risk your changes?')
    expect(question).toHaveAccessibleDescription(
      'Cancelling on Oracle can close your database session and roll back any uncommitted changes. The query keeps running until you decide.',
    )
    expect(within(question).getByRole('button', { name: 'Keep running' })).toHaveFocus()
    expect(cancels).toBe(0)

    await ui.choose('Keep running')
    await noQuestion()
    expect(cancels).toBe(0)
    await ui.answer(0, HttpResponse.json(rows(uncommitted)))
    await waitFor(() =>
      expect(ui.store.getState().resultRuns['file:1'][0].results[0].status).toBe('ok'),
    )
    expect(ui.store.getState().sessions[7]).toBe('session-7')
  })

  it('keeps the query running on Escape', async () => {
    const ui = setup(uncommitted)
    await ui.run()
    await ui.cancel()
    await ui.question()
    await ui.user.keyboard('{Escape}')
    await noQuestion()
    expect(cancels).toBe(0)
  })

  it('keeps the open transaction when Oracle stops only the statement after confirmation', async () => {
    const ui = setup(uncommitted)
    await ui.run()
    await ui.cancel()
    await ui.choose('Cancel query')
    await waitFor(() => expect(cancels).toBe(1))
    await ui.answer(0, cancelled('query_cancelled'))

    expect(await screen.findByText('Query cancelled')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(ui.store.getState().sessions[7]).toBe('session-7')
    expect(ui.store.getState().transactions[7]).toMatchObject({
      open: true,
      cancelDiscardsChanges: true,
    })
  })

  it('shows what ended, and does not run the next statement in auto-commit mode', async () => {
    const ui = setup(uncommitted)
    await ui.run()
    await ui.cancel()
    await ui.choose('Cancel query')
    await waitFor(() => expect(cancels).toBe(1))
    await ui.answer(0, sessionClosed())

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Your Oracle database session was closed. Your open transaction, with any uncommitted changes, is rolled back once Oracle has ended the query, and can hold locks until then. After you reconnect, the connection is in auto-commit mode.',
    )
    expect(screen.getByText(/It may still be running/)).toBeInTheDocument()
    expect(ui.store.getState().sessions[7]).toBeUndefined()
    expect(ui.store.getState().transactions[7]?.open).toBe(false)
    expect(await screen.findByRole('button', { name: 'Connect' })).toBeInTheDocument()

    await ui.user.click(screen.getByRole('button', { name: 'Run' }))
    expect(toast.warning).toHaveBeenCalledWith('Not connected to Billing.', expect.anything())
    expect(queries).toHaveLength(1)
  })

  it.each([
    ['finishes', () => HttpResponse.json(rows(uncommitted))],
    ['fails', () => HttpResponse.json({ error: { message: 'No.' } }, { status: 422 })],
  ])('closes the question and cancels nothing when the query %s first', async (_, response) => {
    const ui = setup(uncommitted)
    await ui.run()
    await ui.cancel()
    await ui.question()
    await ui.answer(0, response())

    await noQuestion()
    expect(cancels).toBe(0)
    expect(toast.info).toHaveBeenCalledWith(
      'The query ended before you answered. Nothing was cancelled.',
    )
  })

  it('does not ask when nothing would be lost, and keeps the transaction', async () => {
    const ui = setup(kept)
    await ui.run()
    await ui.cancel()
    await waitFor(() => expect(cancels).toBe(1))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    await ui.answer(0, cancelled('query_cancelled'))

    expect(await screen.findByText('Query cancelled')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(ui.store.getState().transactions[7].open).toBe(true)
  })

  it('says that the database rolled the transaction back and keeps the session', async () => {
    const ui = setup(kept)
    await ui.run()
    await ui.cancel()
    transactionOnServer = { mode: 'manual', open: false, pending_statements: 0, statements: [] }
    await ui.answer(0, cancelled('query_cancelled', { transaction_rolled_back: true }))

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Oracle also rolled back your open transaction.',
    )
    expect(ui.store.getState().sessions[7]).toBe('session-7')
    await waitFor(() => expect(ui.store.getState().transactions[7].open).toBe(false))
    expect(ui.store.getState().transactions[7].mode).toBe('manual')
  })

  it('does not ask while the query only waits for a page of another result', async () => {
    const ui = setup(uncommitted)
    ui.store.setState({
      resultRuns: {
        'file:2': [
          {
            id: 'run-old',
            tabId: 'file:2',
            selectedIndex: 0,
            createdAt: 0,
            connectionId: 7,
            results: [
              {
                status: 'ok',
                sql: 'SELECT many',
                connectionId: 7,
                durationMs: 1,
                isFetchingNextPage: true,
                data: { ...rows(kept), exhausted: false, query_cursor_id: 'cursor-1' } as never,
              },
            ],
          },
        ],
      },
    })
    await ui.run()
    await ui.cancel()
    await waitFor(() => expect(cancels).toBe(1))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    await ui.answer(0, cancelled('query_cancelled'))
  })

  it('asks about the changes a script has made so far, until the whole script ends', async () => {
    const ui = setup(kept, [fileTab(1, 'report.sql', 'UPDATE a;\nSELECT b;\nSELECT c;')])
    await waitFor(() => expect(ui.store.getState().transactions[7]?.open).toBe(true))
    await ui.user.click(await screen.findByRole('button', { name: 'More run options' }))
    await ui.user.click(await screen.findByRole('menuitem', { name: 'Run All' }))
    await waitFor(() => expect(queries).toHaveLength(1))
    await ui.answer(0, HttpResponse.json(rows(uncommitted)))
    await waitFor(() => expect(queries).toHaveLength(2))
    await ui.cancel()
    await ui.question()

    await ui.answer(1, HttpResponse.json(rows(uncommitted)))
    await waitFor(() => expect(queries).toHaveLength(3))
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()
    await ui.choose('Cancel query')
    await waitFor(() => expect(cancels).toBe(1))
    await ui.answer(2, sessionClosed())
  })

  it('refreshes the state when a statement finished just before its cancel', async () => {
    const ui = setup(uncommitted)
    await ui.run()
    await ui.cancel()
    await ui.choose('Cancel query')
    await waitFor(() => expect(cancels).toBe(1))
    server.use(
      http.get(`${oracle}/transaction`, () =>
        HttpResponse.json(
          { error: { code: 'database_session_unavailable', message: 'Gone.' } },
          { status: 410 },
        ),
      ),
    )
    await ui.answer(0, HttpResponse.json(rows(uncommitted)))

    await waitFor(() =>
      expect(toast.warning).toHaveBeenCalledWith(
        expect.stringContaining('Your Oracle database session was closed'),
        { duration: Infinity },
      ),
    )
    expect(ui.store.getState().sessions[7]).toBeUndefined()
  })

  describe('by closing its tab', () => {
    const closeReport = (ui: ReturnType<typeof setup>) =>
      ui.user.click(screen.getByRole('button', { name: 'Close report.sql' }))

    it('keeps the tab and the query when the user wants it to go on', async () => {
      const ui = setup(uncommitted)
      await ui.run()
      await closeReport(ui)
      await ui.choose('Keep running')
      await noQuestion()
      expect(ui.openIds()).toEqual(['file:1', 'file:2'])
      expect(cancels).toBe(0)
      expect(ui.store.getState().runningTabs['file:1']).toBe(true)
    })

    it('cancels, says what ended, and closes the tab without another question', async () => {
      const ui = setup(uncommitted)
      await ui.run()
      await closeReport(ui)
      await ui.choose('Cancel query')
      await waitFor(() => expect(cancels).toBe(1))
      await ui.answer(0, sessionClosed())

      await waitFor(() => expect(ui.openIds()).toEqual(['file:2']))
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      expect(toast.warning).toHaveBeenCalledWith(
        expect.stringContaining('Your Oracle database session was closed'),
        { duration: Infinity },
      )
    })

    it('closes the tab without a cancel when the query ends first', async () => {
      const ui = setup(uncommitted)
      await ui.run()
      await closeReport(ui)
      await ui.question()
      await ui.answer(0, HttpResponse.json(rows(uncommitted)))
      await waitFor(() => expect(ui.openIds()).toEqual(['file:2']))
      expect(cancels).toBe(0)
    })

    it('asks only about the transaction when it is the last tab', async () => {
      const ended = { mode: 'manual', open: false, pending_statements: 0, statements: [] }
      const ui = setup(uncommitted, [fileTab(1, 'report.sql')])
      server.use(
        http.post(`${oracle}/transaction/rollback`, () => {
          queries[0].answer(HttpResponse.json(rows(uncommitted)))
          return HttpResponse.json(ended)
        }),
      )
      await ui.run()
      await closeReport(ui)
      expect(await ui.question()).toHaveAccessibleName(
        'Commit or roll back before closing this tab?',
      )
      await ui.choose('Roll back')
      await waitFor(() => expect(ui.openIds()).toEqual([]))
      expect(cancels).toBe(0)
    })

    it('says so when the database rolls back because the request ended', async () => {
      const ui = setup(kept)
      await ui.run()
      await closeReport(ui)
      transactionOnServer = { mode: 'manual', open: false, pending_statements: 0, statements: [] }
      await ui.user.click(await screen.findByRole('button', { name: 'Close anyway' }))
      await waitFor(() => expect(ui.openIds()).toEqual(['file:2']))
      await waitFor(() =>
        expect(toast.warning).toHaveBeenCalledWith(
          'Oracle also rolled back your open transaction.',
          { duration: Infinity },
        ),
      )
    })

    it('keeps the tab when another window closes it', async () => {
      const ui = setup(uncommitted)
      await ui.run()
      let receive: (event: MessageEvent) => void = () => {}
      createStoreSync(ui.store, {
        addEventListener: (_type, listener) => (receive = listener),
        removeEventListener: vi.fn(),
        postMessage: vi.fn(),
        close: vi.fn(),
      })
      const closeRemotely = () =>
        act(() =>
          receive(
            new MessageEvent('message', {
              data: { type: 'tab-closed', tabId: 'file:1', connectionId: 7 },
            }),
          ),
        )
      closeRemotely()
      expect(ui.openIds()).toContain('file:1')
      await ui.answer(0, HttpResponse.json(rows(uncommitted)))
      await waitFor(() => expect(ui.store.getState().runningTabs['file:1']).toBe(false))
      closeRemotely()
      expect(ui.openIds()).not.toContain('file:1')
    })
  })
})
