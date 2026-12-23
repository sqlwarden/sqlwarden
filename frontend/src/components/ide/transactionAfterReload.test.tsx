import { QueryClientProvider } from '@tanstack/react-query'
import { renderHook, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Workspace } from '#/lib/api/types'
import { connectionFixture } from '#/test/fixtures'
import { createTestQueryClient } from '#/test/render'
import { server } from '#/test/server'
import { IdeToolbar } from './IdeToolbar'
import { openTransactionConnections } from './openTransactions'
import { useWorkspaceTransactionHydration } from './transactionState'
import { createEditorViewRegistry, EditorViewRegistryContext } from './useEditorViewRegistry'
import { createYDocRegistry, YDocRegistryContext } from './useYDocRegistry'
import { createIdeStore, IdeStoreContext } from './useIdeStore'

/** IndexedDB, which survives a reload. */
const { storage } = vi.hoisted(() => ({ storage: new Map<string, unknown>() }))
vi.mock('idb-keyval', () => ({
  get: (key: string) => Promise.resolve(storage.get(key) ?? null),
  set: (key: string, value: unknown) => Promise.resolve(void storage.set(key, value)),
  del: (key: string) => Promise.resolve(void storage.delete(key)),
}))

const workspace: Workspace = {
  id: 3,
  org_id: 1,
  owner_type: 'org',
  owner_id: 1,
  name: 'Analytics',
  environment_count: 1,
  connection_count: 1,
  created_at: '',
  updated_at: '',
}

const transactionURL = '/api/v1/orgs/acme/workspaces/3/connections/7/transaction'

// A reload must never cost the user a transaction. The page keeps only the
// database session id; everything about the transaction comes from the server.
describe('an open transaction after a page reload', () => {
  let open: boolean
  let ended: string[]

  beforeEach(async () => {
    storage.clear()
    open = true
    ended = []
    const status = () => ({
      mode: 'manual',
      open,
      pending_statements: open ? 1 : 0,
      statements: open ? ['update prices set amount = 1'] : [],
    })
    const requireSession = (request: Request) =>
      expect(request.headers.get('X-Warden-Session')).toBe('session-7')
    server.use(
      http.get(transactionURL, ({ request }) => {
        requireSession(request)
        return HttpResponse.json(status())
      }),
      http.post(`${transactionURL}/:action`, ({ request, params }) => {
        requireSession(request)
        ended.push(String(params.action))
        open = false
        return HttpResponse.json(status())
      }),
      http.get('/api/v1/orgs/acme/workspaces/3/environments', () =>
        HttpResponse.json({ items: [], page: 1, page_size: 100, total: 0 }),
      ),
      http.get('/api/v1/orgs/acme/workspaces/3/connections', () =>
        HttpResponse.json({
          items: [connectionFixture()],
          page: 1,
          page_size: 100,
          total: 1,
        }),
      ),
      http.get('/api/v1/engines/postgres', () =>
        HttpResponse.json({ id: 'postgres', display_name: 'PostgreSQL', capabilities: {} }),
      ),
    )

    const beforeReload = createIdeStore('acme', 1)
    await waitFor(() => expect(beforeReload.persist.hasHydrated()).toBe(true))
    beforeReload.getState().openConsole(workspace, [], 7, 'postgres')
    beforeReload.getState().setSession(7, 'session-7')
    await waitFor(() => expect(JSON.stringify([...storage.values()])).toContain('session-7'))
  })

  async function reload() {
    const store = createIdeStore('acme', 1)
    await waitFor(() => expect(store.persist.hasHydrated()).toBe(true))
    expect(store.getState().transactions).toEqual({})
    return store
  }

  it.each([
    ['Commit', 'commit'],
    ['Rollback', 'rollback'],
  ])('is still shown, and %s ends it', async (button, action) => {
    const store = await reload()
    render(
      <QueryClientProvider client={createTestQueryClient()}>
        <IdeStoreContext.Provider value={store}>
          <EditorViewRegistryContext.Provider value={createEditorViewRegistry()}>
            <YDocRegistryContext.Provider value={createYDocRegistry(1, 'acme')}>
              <IdeToolbar
                orgSlug="acme"
                workspace={workspace}
                groupId={store.getState().activeGroupId[3]}
              />
            </YDocRegistryContext.Provider>
          </EditorViewRegistryContext.Provider>
        </IdeStoreContext.Provider>
      </QueryClientProvider>,
    )
    await userEvent.setup().click(await screen.findByRole('button', { name: button }))
    await waitFor(() => expect(ended).toEqual([action]))
    await waitFor(() =>
      expect(screen.queryByRole('button', { name: button })).not.toBeInTheDocument(),
    )
  })

  it('is known before the user visits a tab of its connection', async () => {
    const store = await reload()
    renderHook(() => useWorkspaceTransactionHydration('acme', 3, [7, 8]), {
      wrapper: ({ children }) => (
        <IdeStoreContext.Provider value={store}>{children}</IdeStoreContext.Provider>
      ),
    })
    await waitFor(() => expect(openTransactionConnections(store.getState())).toEqual([7]))
  })
})
