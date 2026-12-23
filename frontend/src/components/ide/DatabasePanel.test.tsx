import { QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { http, HttpResponse } from 'msw'
import { Toaster } from 'sonner'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createGate } from '#/test/gate'
import { createTestQueryClient } from '#/test/render'
import { server } from '#/test/server'
import { createIdeStore, IdeStoreContext } from './useIdeStore'
import { DatabasePanel } from './DatabasePanel'
import { ContextMenuProvider } from '#/components/ui/context-menu'
import { ConnectionLayoutProvider } from './useConnectionLayout'
import { createEditorViewRegistry, EditorViewRegistryContext } from './useEditorViewRegistry'

vi.mock('idb-keyval', () => ({
  get: vi.fn(() => Promise.resolve(null)),
  set: vi.fn(() => Promise.resolve()),
  del: vi.fn(() => Promise.resolve()),
}))

const workspace = {
  id: 3,
  org_id: 1,
  owner_type: 'org' as const,
  owner_id: 1,
  name: 'Analytics',
  environment_count: 1,
  connection_count: 1,
  created_at: '',
  updated_at: '',
}

function stubEmptySchemaTree() {
  server.use(
    http.get('/api/v1/orgs/acme/workspaces/3/connections/7/schema/tree', () =>
      HttpResponse.json({
        system_objects: false,
        root: {
          label: 'Connection',
          icon: 'connection',
          leaf: false,
          folders: [],
          scope: false,
          relational: false,
          supports_diagram: false,
          has_definition: false,
          show_all_databases: false,
          column: false,
        },
        nodes: {},
      }),
    ),
  )
}

describe('DatabasePanel', () => {
  let store: ReturnType<typeof createIdeStore>

  beforeEach(() => {
    store = createIdeStore('acme', 1, 'ephemeral')
    localStorage.clear()
  })

  function handlers(
    items: 'empty' | 'populated',
    environmentPermissions: string[] = [],
    workspacePermissions: string[] = [],
  ) {
    const environmentPermissionRequests = vi.fn()
    server.use(
      http.get('/api/v1/orgs/acme/permissions/effective', ({ request }) => {
        const url = new URL(request.url)
        const isEnvironment = url.searchParams.get('resource_type') === 'environment'
        if (isEnvironment) environmentPermissionRequests()
        return HttpResponse.json({
          resource_type: isEnvironment ? 'environment' : 'workspace',
          resource_id: isEnvironment ? 2 : 3,
          permissions: isEnvironment ? environmentPermissions : workspacePermissions,
        })
      }),
      http.get('/api/v1/orgs/acme/workspaces/3/environments', () =>
        HttpResponse.json({
          items:
            items === 'populated'
              ? [{ id: 2, workspace_id: 3, name: 'Production', created_at: '', updated_at: '' }]
              : [],
          page: 1,
          page_size: 100,
          total: items === 'populated' ? 1 : 0,
        }),
      ),
      http.get('/api/v1/orgs/acme/workspaces/3/connections', () =>
        HttpResponse.json({
          items:
            items === 'populated'
              ? [
                  {
                    id: 7,
                    workspace_id: 3,
                    environment_id: 2,
                    name: 'analytics-pg',
                    driver: 'postgres',
                    access_mode: 'open',
                    created_at: '',
                    updated_at: '',
                  },
                ]
              : [],
          page: 1,
          page_size: 100,
          total: items === 'populated' ? 1 : 0,
        }),
      ),
    )
    return environmentPermissionRequests
  }

  function renderPanel(options: { groupByEnvironment?: boolean; splitView?: boolean } = {}) {
    if (options.groupByEnvironment !== undefined) {
      localStorage.setItem(
        'sqlwarden.preference.connection_group_by_environment',
        String(options.groupByEnvironment),
      )
    }
    if (options.splitView !== undefined) {
      localStorage.setItem('sqlwarden.preference.connection_split_view', String(options.splitView))
    }
    const rootRoute = createRootRoute({
      component: () => (
        <IdeStoreContext.Provider value={store}>
          <EditorViewRegistryContext.Provider value={createEditorViewRegistry()}>
            <ConnectionLayoutProvider>
              <ContextMenuProvider>
                <DatabasePanel orgSlug="acme" workspace={workspace} />
                <Toaster />
              </ContextMenuProvider>
            </ConnectionLayoutProvider>
          </EditorViewRegistryContext.Provider>
        </IdeStoreContext.Provider>
      ),
    })
    const router = createRouter({
      routeTree: rootRoute,
      history: createMemoryHistory({ initialEntries: ['/'] }),
    })
    return {
      user: userEvent.setup(),
      ...render(
        <QueryClientProvider client={createTestQueryClient()}>
          <RouterProvider router={router} />
        </QueryClientProvider>,
      ),
    }
  }

  it('shows a stable loading state while explorer queries are pending', async () => {
    const response = createGate()
    server.use(
      http.get('/api/v1/orgs/acme/permissions/effective', async () => {
        await response.opened
        return HttpResponse.json({ resource_type: 'workspace', resource_id: 3, permissions: [] })
      }),
      http.get('/api/v1/orgs/acme/workspaces/3/environments', async () => {
        await response.opened
        return HttpResponse.json({ items: [], page: 1, page_size: 100, total: 0 })
      }),
      http.get('/api/v1/orgs/acme/workspaces/3/connections', async () => {
        await response.opened
        return HttpResponse.json({ items: [], page: 1, page_size: 100, total: 0 })
      }),
    )

    renderPanel()
    expect(await screen.findByText('Loading...')).toBeInTheDocument()

    response.open()
    expect(await screen.findByText('No environments available.')).toBeInTheDocument()
    expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
  })

  it('shows the empty environment state', async () => {
    handlers('empty')
    renderPanel()
    expect(await screen.findByText('No environments available.')).toBeInTheDocument()
  })

  it('offers retry when explorer requests fail', async () => {
    server.use(
      http.get('/api/v1/orgs/acme/permissions/effective', () =>
        HttpResponse.json({ resource_type: 'workspace', resource_id: 3, permissions: [] }),
      ),
      http.get('/api/v1/orgs/acme/workspaces/3/environments', () =>
        HttpResponse.json({ error: { message: 'Unavailable' } }, { status: 500 }),
      ),
      http.get('/api/v1/orgs/acme/workspaces/3/connections', () =>
        HttpResponse.json({ error: { message: 'Unavailable' } }, { status: 500 }),
      ),
    )

    renderPanel()
    expect(await screen.findByText('Failed to load connections.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
  })

  it('selects a connection without opening a tab on a single click', async () => {
    handlers('populated')
    const { user } = renderPanel()

    const connectionName = await screen.findByText('analytics-pg')
    await user.click(connectionName)
    expect(store.getState().tabs).toEqual([])
  })

  it('opens a connection tab from the context menu Open action', async () => {
    handlers('populated')
    const { user } = renderPanel()

    const connectionName = await screen.findByText('analytics-pg')
    fireEvent.contextMenu(connectionName)
    await user.click(await screen.findByRole('menuitem', { name: 'Open' }))

    expect(store.getState().tabs).toEqual([
      expect.objectContaining({ id: 'connection:7', connectionId: 7 }),
    ])
  })

  it.each([
    [
      'says when some database sessions are still open',
      202,
      'Connection deletedSome database sessions are still open. SQLWarden is ending them.',
    ],
    ['says nothing more when all database sessions are closed', 204, 'Connection deleted'],
  ])('deletes a connection from its menu and %s', async (_, status, message) => {
    handlers('populated', [], ['conn:delete'])
    server.use(
      http.delete('/api/v1/orgs/acme/workspaces/3/connections/7', () =>
        status === 202
          ? HttpResponse.json({ session_revocation: { status: 'pending' } }, { status })
          : new HttpResponse(null, { status }),
      ),
    )
    const { user } = renderPanel()

    fireEvent.contextMenu(await screen.findByText('analytics-pg'))
    await user.click(await screen.findByRole('menuitem', { name: 'Delete connection' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Delete connection?' })
    await user.click(within(dialog).getByRole('button', { name: 'Delete' }))

    const toast = (await screen.findByText('Connection deleted')).closest('[data-sonner-toast]')
    expect(toast?.textContent).toBe(message)
  })

  it('defaults to split view grouped by environment', async () => {
    handlers('populated')
    renderPanel()

    expect(await screen.findByPlaceholderText('Filter connections…')).toBeInTheDocument()
    expect(await screen.findByText('Production')).toBeInTheDocument()
  })

  it('turns off split view from the explorer layout settings menu', async () => {
    handlers('populated')
    const { user } = renderPanel()
    await screen.findByText('analytics-pg')

    fireEvent.click(screen.getByRole('button', { name: /explorer layout/i }))
    const splitItem = await screen.findByRole('menuitemcheckbox', { name: 'Split view' })
    expect(splitItem).toHaveAttribute('aria-checked', 'true')
    await user.click(splitItem)

    expect(localStorage.getItem('sqlwarden.preference.connection_split_view')).toBe('false')
    expect(screen.queryByPlaceholderText('Filter connections…')).not.toBeInTheDocument()
  })

  it('turns off group by environment from the explorer layout settings menu', async () => {
    handlers('populated')
    const { user } = renderPanel({ splitView: false })
    await screen.findByText('Production')

    await user.click(screen.getByRole('button', { name: /explorer layout/i }))
    const groupItem = await screen.findByRole('menuitemcheckbox', { name: /group by environment/i })
    expect(groupItem).toHaveAttribute('aria-checked', 'true')
    await user.click(groupItem)

    expect(localStorage.getItem('sqlwarden.preference.connection_group_by_environment')).toBe(
      'false',
    )
    expect(await screen.findByText('analytics-pg')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Filter by environment' })).toBeInTheDocument()
  })

  it('runs a connection schema refresh through the backend endpoint', async () => {
    handlers('populated')
    store.getState().setSession(7, 'session-7')
    let refreshes = 0
    server.use(
      http.post('/api/v1/orgs/acme/workspaces/3/connections/7/schema/refresh', () => {
        refreshes++
        return HttpResponse.json({
          status: 'ok',
          mode: 'persistent',
          snapshot_id: 'snapshot-2',
          generated_at: '2026-08-06T00:00:00Z',
        })
      }),
    )
    const { user } = renderPanel()

    const connectionName = await screen.findByText('analytics-pg')
    fireEvent.contextMenu(connectionName)
    await user.click(await screen.findByRole('menuitem', { name: 'Refresh schema' }))

    await waitFor(() => expect(refreshes).toBe(1))
  })

  it('shows a non-interactive spinner on the connection row while refreshing and blocks a duplicate refresh', async () => {
    handlers('populated')
    store.getState().setSession(7, 'session-7')
    let refreshes = 0
    const response = createGate()
    server.use(
      http.post('/api/v1/orgs/acme/workspaces/3/connections/7/schema/refresh', async () => {
        refreshes++
        await response.opened
        return HttpResponse.json({
          status: 'ok',
          mode: 'persistent',
          snapshot_id: 'snapshot-2',
          generated_at: '2026-08-06T00:00:00Z',
        })
      }),
    )
    const { user } = renderPanel({ splitView: false })

    const connectionName = await screen.findByText('analytics-pg')
    fireEvent.contextMenu(connectionName)
    await user.click(await screen.findByRole('menuitem', { name: 'Refresh schema' }))

    expect(await screen.findByLabelText('Refreshing schema')).toBeInTheDocument()

    fireEvent.contextMenu(connectionName)
    expect(await screen.findByRole('menuitem', { name: 'Refresh schema' })).toHaveAttribute(
      'aria-disabled',
      'true',
    )

    response.open()
    await waitFor(() =>
      expect(screen.queryByLabelText('Refreshing schema')).not.toBeInTheDocument(),
    )
    expect(refreshes).toBe(1)
  })

  async function renderExpandedTree() {
    handlers('populated')
    stubEmptySchemaTree()
    store.getState().setSession(7, 'session-7')
    const disconnected = vi.fn()
    server.use(
      http.delete('/api/v1/orgs/acme/workspaces/3/connections/7/session', () => {
        disconnected()
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderPanel({ splitView: false })
    await screen.findByText('analytics-pg')
    await user.click(screen.getByRole('button', { name: 'Expand schema' }))
    expect(await screen.findByRole('button', { name: 'Collapse schema' })).toBeInTheDocument()

    async function chooseDisconnect() {
      fireEvent.contextMenu(screen.getByText('analytics-pg'))
      await user.click(await screen.findByRole('menuitem', { name: 'Disconnect' }))
    }
    return { user, disconnected, chooseDisconnect }
  }

  async function expectTreeCollapsed() {
    await waitFor(() =>
      expect(screen.queryByRole('button', { name: 'Collapse schema' })).not.toBeInTheDocument(),
    )
    expect(screen.queryByRole('button', { name: 'Expand schema' })).not.toBeInTheDocument()
  }

  it('collapses an expanded connection schema tree when the connection disconnects', async () => {
    const { chooseDisconnect, disconnected } = await renderExpandedTree()

    await chooseDisconnect()

    await expectTreeCollapsed()
    expect(disconnected).toHaveBeenCalledTimes(1)
  })

  it('collapses the tree when the session was noticed as ended while disconnecting', async () => {
    const { chooseDisconnect } = await renderExpandedTree()
    const response = createGate()
    server.use(
      http.delete('/api/v1/orgs/acme/workspaces/3/connections/7/session', async () => {
        await response.opened
        return new HttpResponse(null, { status: 204 })
      }),
    )

    await chooseDisconnect()
    store.getState().syncSessions({}, [7])
    expect(await screen.findByText(/^Not connected\./)).toBeInTheDocument()
    response.open()

    await expectTreeCollapsed()
  })

  it.each([
    ['Commit', 'commit'],
    ['Roll back', 'rollback'],
  ])(
    'collapses the tree when Disconnect continues after "%s" in the dialog',
    async (label, action) => {
      store.getState().setTransactionState(7, {
        mode: 'manual',
        open: true,
        pendingStatements: 1,
        statements: [],
      })
      server.use(
        http.post(`/api/v1/orgs/acme/workspaces/3/connections/7/transaction/${action}`, () =>
          HttpResponse.json({
            mode: 'manual',
            open: false,
            pending_statements: 0,
            statements: [],
          }),
        ),
      )

      const { user, chooseDisconnect, disconnected } = await renderExpandedTree()

      await chooseDisconnect()
      await user.click(await screen.findByRole('button', { name: label }))

      await expectTreeCollapsed()
      expect(disconnected).toHaveBeenCalledTimes(1)
    },
  )

  it.each([
    ['a request', () => store.getState().clearSession(7)],
    ['the session list', () => store.getState().syncSessions({}, [7])],
  ])('keeps the tree open when %s shows that the session ended', async (_, endSession) => {
    await renderExpandedTree()

    endSession()

    expect(await screen.findByText(/^Not connected\. Showing cached objects\./)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Connect' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Collapse schema' })).toBeInTheDocument()
  })

  it('opens connection creation from an environment quick action', async () => {
    handlers('populated', ['conn:create'])
    const { user } = renderPanel({ splitView: false })

    const environment = await screen.findByText('Production')
    await waitFor(() => expect(screen.getByLabelText('New connection in Production')).toBeVisible())
    fireEvent.contextMenu(environment)
    await user.click(await screen.findByRole('menuitem', { name: 'New connection here' }))

    expect(await screen.findByRole('heading', { name: 'Choose a database' })).toBeInTheDocument()
  })

  it('renames an environment while preserving its description', async () => {
    const environmentPermissionRequests = handlers('populated', ['env:write'])
    let requestBody: unknown
    server.use(
      http.patch('/api/v1/orgs/acme/workspaces/3/environments/2', async ({ request }) => {
        requestBody = await request.json()
        return HttpResponse.json({
          id: 2,
          workspace_id: 3,
          name: 'Primary',
          description: 'Customer traffic',
          created_at: '',
          updated_at: '',
        })
      }),
      http.get('/api/v1/orgs/acme/workspaces/3/environments', () =>
        HttpResponse.json({
          items: [
            {
              id: 2,
              workspace_id: 3,
              name: 'Production',
              description: 'Customer traffic',
              created_at: '',
              updated_at: '',
            },
          ],
          page: 1,
          page_size: 100,
          total: 1,
        }),
      ),
    )
    const { user } = renderPanel({ splitView: false })

    const environment = await screen.findByText('Production')
    await waitFor(() => expect(environmentPermissionRequests).toHaveBeenCalled())
    fireEvent.contextMenu(environment)
    await user.click(await screen.findByRole('menuitem', { name: 'Rename environment' }))
    const name = await screen.findByRole('textbox', { name: 'Name' })
    expect(name).toHaveValue('Production')
    await user.clear(name)
    await user.type(name, 'Primary')
    await user.click(screen.getByRole('button', { name: 'Rename' }))

    await waitFor(() =>
      expect(requestBody).toEqual({ name: 'Primary', description: 'Customer traffic' }),
    )
  })

  it('blocks deleting an environment that still has connections', async () => {
    const environmentPermissionRequests = handlers('populated', ['env:delete'])
    const { user } = renderPanel({ splitView: false })

    const environment = await screen.findByText('Production')
    await waitFor(() => expect(environmentPermissionRequests).toHaveBeenCalled())
    fireEvent.contextMenu(environment)
    await user.click(await screen.findByRole('menuitem', { name: 'Delete environment' }))

    expect(await screen.findByText(/contains 1 connection/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Delete' })).toBeDisabled()
  })

  it('deletes an empty environment and removes it from the explorer', async () => {
    let deleted = false
    let deleteCalls = 0
    const environmentPermissionRequests = vi.fn()
    server.use(
      http.get('/api/v1/orgs/acme/permissions/effective', ({ request }) => {
        const url = new URL(request.url)
        const isEnvironment = url.searchParams.get('resource_type') === 'environment'
        if (isEnvironment) environmentPermissionRequests()
        return HttpResponse.json({
          resource_type: isEnvironment ? 'environment' : 'workspace',
          resource_id: isEnvironment ? 2 : 3,
          permissions: isEnvironment ? ['env:delete'] : [],
        })
      }),
      http.get('/api/v1/orgs/acme/workspaces/3/environments', () =>
        HttpResponse.json({
          items: deleted
            ? []
            : [{ id: 2, workspace_id: 3, name: 'Production', created_at: '', updated_at: '' }],
          page: 1,
          page_size: 100,
          total: deleted ? 0 : 1,
        }),
      ),
      http.get('/api/v1/orgs/acme/workspaces/3/connections', () =>
        HttpResponse.json({ items: [], page: 1, page_size: 100, total: 0 }),
      ),
      http.delete('/api/v1/orgs/acme/workspaces/3/environments/2', () => {
        deleteCalls++
        deleted = true
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderPanel({ splitView: false })

    const environment = await screen.findByText('Production')
    await waitFor(() => expect(environmentPermissionRequests).toHaveBeenCalled())
    fireEvent.contextMenu(environment)
    await user.click(await screen.findByRole('menuitem', { name: 'Delete environment' }))
    await user.click(await screen.findByRole('button', { name: 'Delete' }))

    await waitFor(() => expect(deleteCalls).toBe(1))
    expect(await screen.findByText('No environments available.')).toBeInTheDocument()
  })

  it('shows a connect CTA in the split view schema pane for an unconnected connection', async () => {
    handlers('populated')
    stubEmptySchemaTree()
    const { user } = renderPanel()

    await user.click(await screen.findByText('analytics-pg'))
    expect(await screen.findByText(/^Not connected\./)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Connect' })).toBeInTheDocument()
  })

  it('filters the split view connection list by name', async () => {
    handlers('populated')
    renderPanel()

    await screen.findByText('analytics-pg')
    fireEvent.change(screen.getByPlaceholderText('Filter connections…'), {
      target: { value: 'nonexistent' },
    })

    expect(screen.queryByText('analytics-pg')).not.toBeInTheDocument()
  })

  it('shows a header with a refresh action for the selected connection in the split view schema pane', async () => {
    handlers('populated')
    store.getState().setSession(7, 'session-7')
    const { user } = renderPanel()

    await user.click(await screen.findByText('analytics-pg'))
    expect(await screen.findByRole('button', { name: 'Refresh schema' })).toBeInTheDocument()
  })

  it('maximizes the schema pane from the split view and restores it', async () => {
    handlers('populated')
    const { user } = renderPanel()

    await user.click(await screen.findByText('analytics-pg'))
    await user.click(screen.getByRole('button', { name: 'Maximize schema panel' }))
    expect(
      await screen.findByRole('button', { name: 'Restore connections panel' }),
    ).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Restore connections panel' }))
    expect(await screen.findByRole('button', { name: 'Maximize schema panel' })).toBeInTheDocument()
  })

  it('maximizes the connections panel from the explorer header and restores it', async () => {
    handlers('populated')
    const { user } = renderPanel()
    await screen.findByText('analytics-pg')

    expect(screen.queryByRole('button', { name: 'Maximize connections panel' })).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Maximize connections panel' }))
    expect(await screen.findByRole('button', { name: 'Restore schema panel' })).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Restore schema panel' }))
    expect(
      await screen.findByRole('button', { name: 'Maximize connections panel' }),
    ).toBeInTheDocument()
  })

  it('hides the connections panel maximize control outside split view', async () => {
    handlers('populated')
    renderPanel({ splitView: false })
    await screen.findByText('Production')

    expect(
      screen.queryByRole('button', { name: 'Maximize connections panel' }),
    ).not.toBeInTheDocument()
  })

  it('persists a maximized pane across remount', async () => {
    handlers('populated')
    const { user, unmount } = renderPanel()

    await user.click(await screen.findByRole('button', { name: 'Maximize connections panel' }))
    expect(await screen.findByRole('button', { name: 'Restore schema panel' })).toBeInTheDocument()
    unmount()

    renderPanel()
    expect(await screen.findByRole('button', { name: 'Restore schema panel' })).toBeInTheDocument()
  })
})
