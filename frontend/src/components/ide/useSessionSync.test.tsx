import type { PropsWithChildren } from 'react'
import { QueryClientProvider } from '@tanstack/react-query'
import { renderHook, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import type { Workspace } from '#/lib/api/types'
import { sessionFixture } from '#/test/fixtures'
import { createGate } from '#/test/gate'
import { createTestQueryClient } from '#/test/render'
import { sessionHandler } from '#/test/handlers'
import { server } from '#/test/server'
import { createIdeStore, IdeStoreContext } from './useIdeStore'
import { useSessionSync } from './useSessionSync'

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

describe('useSessionSync', () => {
  let store: ReturnType<typeof createIdeStore>
  let queryClient: ReturnType<typeof createTestQueryClient>

  beforeEach(() => {
    store = createIdeStore('acme', 1, 'ephemeral')
    queryClient = createTestQueryClient()
    store.setState({ sessions: { 7: 'stale', 99: 'other-workspace' } })
    server.use(sessionHandler())
  })

  function wrapper({ children }: PropsWithChildren) {
    return (
      <QueryClientProvider client={queryClient}>
        <IdeStoreContext.Provider value={store}>{children}</IdeStoreContext.Provider>
      </QueryClientProvider>
    )
  }

  function connectionsResponse() {
    return HttpResponse.json({
      items: [
        {
          id: 7,
          workspace_id: 3,
          environment_id: 1,
          name: 'old',
          driver: 'postgres',
          access_mode: 'open',
          created_at: '',
          updated_at: '',
        },
        {
          id: 8,
          workspace_id: 3,
          environment_id: 1,
          name: 'new',
          driver: 'postgres',
          access_mode: 'open',
          created_at: '',
          updated_at: '',
        },
      ],
      page: 1,
      page_size: 100,
      total: 2,
    })
  }

  it('reconciles only sessions belonging to the current workspace', async () => {
    server.use(
      http.get('/api/v1/orgs/acme/workspaces/3/connections', connectionsResponse),
      http.get('/api/v1/orgs/acme/workspaces/3/sessions', () =>
        HttpResponse.json({
          items: [{ connection_id: 8, account_id: 1, session_id: 'session-8' }],
        }),
      ),
    )

    renderHook(() => useSessionSync('acme', workspace), { wrapper })

    await waitFor(() =>
      expect(store.getState().sessions).toEqual({
        8: 'session-8',
        99: 'other-workspace',
      }),
    )
  })

  it('waits for both authoritative inputs before changing persisted state', async () => {
    const response = createGate()
    server.use(
      http.get('/api/v1/orgs/acme/workspaces/3/connections', async () => {
        await response.opened
        return connectionsResponse()
      }),
      http.get('/api/v1/orgs/acme/workspaces/3/sessions', () => HttpResponse.json({ items: [] })),
    )

    renderHook(() => useSessionSync('acme', workspace), { wrapper })
    await waitFor(() => expect(queryClient.isFetching()).toBe(1))
    expect(store.getState().sessions).toEqual({ 7: 'stale', 99: 'other-workspace' })

    response.open()
    await waitFor(() => expect(store.getState().sessions).toEqual({ 99: 'other-workspace' }))
  })
  it("ignores other accounts' sessions returned to policy readers", async () => {
    store.setState({ sessions: { 7: 'previous', 99: 'other-workspace' } })
    server.use(
      http.get('/api/v1/orgs/acme/workspaces/3/connections', connectionsResponse),
      http.get('/api/v1/orgs/acme/workspaces/3/sessions', () =>
        HttpResponse.json({
          items: [
            { connection_id: 7, account_id: 1, session_id: 'mine' },
            { connection_id: 7, account_id: 2, session_id: 'colleague-7' },
            { connection_id: 8, account_id: 2, session_id: 'colleague-8' },
          ],
        }),
      ),
    )

    renderHook(() => useSessionSync('acme', workspace), { wrapper })

    await waitFor(() =>
      expect(store.getState().sessions).toEqual({ 7: 'mine', 99: 'other-workspace' }),
    )
  })

  it('waits for the signed-in account before changing persisted state', async () => {
    const response = createGate()
    server.use(
      http.get('/api/v1/session', async () => {
        await response.opened
        return HttpResponse.json(sessionFixture())
      }),
      http.get('/api/v1/orgs/acme/workspaces/3/connections', connectionsResponse),
      http.get('/api/v1/orgs/acme/workspaces/3/sessions', () => HttpResponse.json({ items: [] })),
    )

    renderHook(() => useSessionSync('acme', workspace), { wrapper })
    await waitFor(() => expect(queryClient.isFetching()).toBe(1))
    expect(store.getState().sessions).toEqual({ 7: 'stale', 99: 'other-workspace' })

    response.open()
    await waitFor(() => expect(store.getState().sessions).toEqual({ 99: 'other-workspace' }))
  })
})
