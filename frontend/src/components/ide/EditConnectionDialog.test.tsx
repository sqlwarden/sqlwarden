import { QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { expect, it, vi } from 'vitest'
import type { Connection } from '#/lib/api/types'
import { connectionDetailFixture } from '#/test/fixtures'
import { connectionFieldsHandler } from '#/test/handlers'
import { createTestQueryClient } from '#/test/render'
import { server } from '#/test/server'
import { EditConnectionDialog } from './EditConnectionDialog'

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

it('warns that saving ends active database sessions before forcing the change', async () => {
  const forced: unknown[] = []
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
    http.get(connectionPath, () => HttpResponse.json(connectionDetailFixture())),
    http.patch(connectionPath, async ({ request }) => {
      const { force } = (await request.json()) as { force?: boolean }
      forced.push(force)
      if (force) return HttpResponse.json({ id: 7 })
      return HttpResponse.json(
        {
          error: {
            code: 'conflict',
            message: 'This connection has active database sessions.',
          },
        },
        { status: 409 },
      )
    }),
  )
  const user = userEvent.setup()
  const onOpenChange = vi.fn()
  render(
    <QueryClientProvider client={createTestQueryClient()}>
      <EditConnectionDialog
        open
        onOpenChange={onOpenChange}
        orgSlug="acme"
        workspaceId={3}
        connection={connection}
      />
    </QueryClientProvider>,
  )

  const host = await screen.findByDisplayValue('db.example.test')
  await user.type(host, '.internal')
  expect(screen.queryByText(/active database sessions/)).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Save' }))

  expect(
    await screen.findByText(
      'This connection has active database sessions. Saving these changes will end them.',
    ),
  ).toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Save anyway' }))

  await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
  expect(forced).toHaveLength(2)
  expect(forced[0]).not.toBe(true)
  expect(forced[1]).toBe(true)
})
