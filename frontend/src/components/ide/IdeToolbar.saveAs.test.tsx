import { QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { describe, expect, it, vi } from 'vitest'
import type { Workspace } from '#/lib/api/types'
import { createTestQueryClient } from '#/test/render'
import { server } from '#/test/server'
import { IdeToolbar } from './IdeToolbar'
import { createEditorViewRegistry, EditorViewRegistryContext } from './useEditorViewRegistry'
import { createYDocRegistry, YDocRegistryContext } from './useYDocRegistry'
import { createIdeStore, IdeStoreContext } from './useIdeStore'

vi.mock('./SaveAsDialog', () => ({
  SaveAsDialog: ({ onSuccess }: { onSuccess: (file: object, etag: string) => void }) => (
    <button onClick={() => onSuccess({ id: 9, name: 'prices.sql' }, 'v1')}>Finish saving</button>
  ),
}))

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

describe('saving a console as a file', () => {
  it('asks about an open transaction before the console closes', async () => {
    const empty = { items: [], page: 1, page_size: 100, total: 0 }
    server.use(
      http.get('/api/v1/orgs/acme/workspaces/3/environments', () => HttpResponse.json(empty)),
      http.get('/api/v1/orgs/acme/workspaces/3/connections', () => HttpResponse.json(empty)),
      http.post('/api/v1/orgs/acme/workspaces/3/connections/7/transaction/rollback', () =>
        HttpResponse.json({ mode: 'manual', open: false, pending_statements: 0, statements: [] }),
      ),
    )
    const store = createIdeStore('acme', 1, 'ephemeral')
    store.getState().openConsole(workspace, [], 7, 'postgres')
    store.getState().setSession(7, 'session-7')
    store.getState().setTransactionState(7, {
      mode: 'manual',
      open: true,
      pendingStatements: 1,
      statements: [],
    })
    const user = userEvent.setup()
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
    const openIds = () => store.getState().tabs.map((tab) => tab.id)

    await user.click(screen.getByRole('button', { name: 'Save file' }))
    await user.click(await screen.findByRole('button', { name: 'Finish saving' }))
    expect(await screen.findByRole('alertdialog')).toBeInTheDocument()
    expect(openIds()).toEqual(['scratch:3:1', 'file:9'])

    await user.click(screen.getByRole('button', { name: 'Roll back' }))
    await waitFor(() => expect(openIds()).toEqual(['file:9']))
  })
})
