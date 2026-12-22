import { QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { toast } from 'sonner'
import { expect, it, vi } from 'vitest'
import type { Connection } from '#/lib/api/types'
import { connectionDetailFixture } from '#/test/fixtures'
import { connectionFieldsHandler } from '#/test/handlers'
import { createTestQueryClient } from '#/test/render'
import { server } from '#/test/server'
import { EditConnectionDialog } from './EditConnectionDialog'

vi.mock('sonner', () => ({ toast: { error: vi.fn(), success: vi.fn() } }))

const connection: Connection = {
  id: 7,
  workspace_id: 3,
  environment_id: 2,
  name: 'analytics-pg',
  driver: 'postgres',
  access_mode: 'open',
  show_system_schemas: false,
  show_all_databases: false,
  needs_reentry: false,
  created_at: '',
  updated_at: '',
}

const connectionPath = '/api/v1/orgs/acme/workspaces/3/connections/7'

type PatchBody = Record<string, unknown> & { force?: boolean; expected_version?: string }

function conflict(code: string, message: string) {
  return HttpResponse.json({ error: { code, message } }, { status: 409 })
}

const activeSessions = () =>
  conflict('connection_active_sessions', 'This connection has active database sessions.')
const changed = () => conflict('connection_changed', 'The connection was changed by someone else.')

/** Renders the dialog over a server whose saved connection the test can change. */
function renderDialog(onPatch: (body: PatchBody) => Response) {
  const saved = { detail: connectionDetailFixture() }
  const patches: PatchBody[] = []
  server.use(
    connectionFieldsHandler(),
    http.get('/api/v1/engines/:engine', ({ params }) =>
      HttpResponse.json({
        id: params.engine,
        display_name: String(params.engine),
        dialect: String(params.engine),
        capabilities: {},
        supports_system_objects: false,
        show_all_databases: false,
      }),
    ),
    http.get(connectionPath, () => HttpResponse.json(saved.detail)),
    http.patch(connectionPath, async ({ request }) => {
      const body = (await request.json()) as PatchBody
      patches.push(body)
      return onPatch(body)
    }),
  )
  const onOpenChange = vi.fn()
  const queryClient = createTestQueryClient()
  render(
    <QueryClientProvider client={queryClient}>
      <EditConnectionDialog
        open
        onOpenChange={onOpenChange}
        orgSlug="acme"
        workspaceId={3}
        connection={connection}
      />
    </QueryClientProvider>,
  )
  return { onOpenChange, patches, queryClient, saved, user: userEvent.setup() }
}

const save = () => screen.getByRole('button', { name: 'Save' })

it('warns that saving ends active database sessions before forcing the change', async () => {
  const { onOpenChange, patches, user } = renderDialog(({ force }) =>
    force ? HttpResponse.json({ id: 7 }) : activeSessions(),
  )

  const host = await screen.findByDisplayValue('db.example.test')
  await user.type(host, '.internal')
  expect(screen.queryByText(/active database sessions/)).not.toBeInTheDocument()
  await user.click(save())

  expect(
    await screen.findByText(
      'This connection has active database sessions. Saving these changes will end them.',
    ),
  ).toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Reload settings' })).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Save anyway' }))

  await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
  expect(patches.map((body) => body.force)).toEqual([false, true])
  expect(patches.map((body) => body.expected_version)).toEqual(['version-1', 'version-1'])
})

it('offers a reload and no forced save when someone else changed the connection', async () => {
  const { onOpenChange, patches, saved, user } = renderDialog(({ expected_version }) =>
    expected_version === 'version-2' ? HttpResponse.json(saved.detail) : changed(),
  )

  const name = await screen.findByDisplayValue('Analytics')
  await user.clear(name)
  await user.type(name, 'renamed')
  saved.detail = connectionDetailFixture({
    version: 'version-2',
    params: { ...saved.detail.params, host: 'moved.example.test' },
  })
  await user.click(save())

  expect(await screen.findByText('This connection was changed by someone else')).toBeInTheDocument()
  expect(screen.queryByText(/active database sessions/)).not.toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Save anyway' })).not.toBeInTheDocument()

  // Editing does not make an outdated form current.
  await user.type(screen.getByDisplayValue('db.example.test'), 'x')
  expect(screen.getByText('This connection was changed by someone else')).toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: 'Reload settings' }))
  expect(await screen.findByDisplayValue('moved.example.test')).toBeInTheDocument()
  expect(screen.queryByDisplayValue('renamed')).not.toBeInTheDocument()
  expect(screen.queryByText('This connection was changed by someone else')).not.toBeInTheDocument()

  await user.click(save())
  await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
  expect(patches.map((body) => body.expected_version)).toEqual(['version-1', 'version-2'])
})

it.each([
  { status: 200, pending: false },
  { status: 202, pending: true },
])('says whether database sessions are still open after a $status save', async (answer) => {
  vi.mocked(toast.success).mockClear()
  const { onOpenChange, user } = renderDialog(() =>
    HttpResponse.json(connectionDetailFixture({ version: 'version-2' }), {
      status: answer.status,
    }),
  )
  await screen.findByDisplayValue('db.example.test')
  await user.click(save())

  await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
  expect(vi.mocked(toast.success).mock.calls).toEqual([
    answer.pending
      ? [
          'Connection updated',
          { description: 'Some database sessions are still open. SQLWarden is ending them.' },
        ]
      : ['Connection updated'],
  ])
})

it('drops the forced save when the connection changes before it is confirmed', async () => {
  const { user } = renderDialog(({ force }) => (force ? changed() : activeSessions()))

  await screen.findByDisplayValue('db.example.test')
  await user.click(save())
  await user.click(await screen.findByRole('button', { name: 'Save anyway' }))

  expect(await screen.findByRole('button', { name: 'Reload settings' })).toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Save anyway' })).not.toBeInTheDocument()
})

it('saves with the version the form was filled from after a background refetch', async () => {
  const { patches, queryClient, saved, user } = renderDialog(changed)
  await screen.findByDisplayValue('db.example.test')

  saved.detail = connectionDetailFixture({ version: 'version-2' })
  await queryClient.refetchQueries()
  await user.click(save())

  await waitFor(() => expect(patches).toHaveLength(1))
  expect(patches[0].expected_version).toBe('version-1')

  await user.click(await screen.findByRole('button', { name: 'Reload settings' }))
  await waitFor(() =>
    expect(screen.queryByRole('button', { name: 'Reload settings' })).not.toBeInTheDocument(),
  )
  await user.click(save())
  await waitFor(() => expect(patches).toHaveLength(2))
  expect(patches[1].expected_version).toBe('version-2')
})

it('shows the server message for any other conflict', async () => {
  const { user } = renderDialog(() => conflict('conflict', 'Something else is in the way.'))
  await screen.findByDisplayValue('db.example.test')
  await user.click(save())

  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Something else is in the way.'))
  expect(screen.queryByRole('button', { name: 'Save anyway' })).not.toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Reload settings' })).not.toBeInTheDocument()
})
