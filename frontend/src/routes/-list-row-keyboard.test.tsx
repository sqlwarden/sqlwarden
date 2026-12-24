import { screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { setAccessToken } from '#/lib/auth/access-token'
import { organizationFixture, sessionFixture } from '#/test/fixtures'
import { sessionHandler, setupStatusHandler } from '#/test/handlers'
import { renderRoute } from '#/test/render'
import { server } from '#/test/server'

const createdAt = '2026-01-01T00:00:00Z'
const organization = organizationFixture({ slug: 'acme', name: 'Acme' })
const org = '/api/v1/orgs/acme'
const workspace = `${org}/workspaces/3`

const list = (...items: object[]) => ({ items, page: 1, page_size: 10, total: items.length })
const role = {
  id: 4,
  name: 'Analyst',
  scope_type: 'org',
  is_builtin: false,
  permissions: [],
  created_at: createdAt,
}
const assignment = {
  binding_kind: 'role',
  binding_id: 9,
  subject_id: 7,
  subject_type: 'account',
  subject_name: 'Ana',
  resource_id: 1,
  resource_type: 'org',
  resource_name: 'Acme',
  role_id: 4,
  role_name: 'Analyst',
  created_at: createdAt,
}
const member = {
  workspace_id: 3,
  account_id: 7,
  email: 'ana@example.com',
  name: 'Ana',
  created_at: createdAt,
  is_direct_member: true,
  membership_sources: [{ type: 'direct' }],
}
const team = {
  workspace_id: 3,
  team_id: 5,
  slug: 'data',
  name: 'Data',
  member_count: 2,
  created_at: createdAt,
}

const lists = [
  { path: '/orgs/acme/policies', api: `${org}/policies`, item: assignment, button: 'Revoke' },
  { path: '/orgs/acme/roles', api: `${org}/roles`, item: role, button: 'Delete' },
  {
    path: '/orgs/acme/workspaces/3/policies',
    api: `${workspace}/policies`,
    item: assignment,
    button: 'Revoke',
  },
  {
    path: '/orgs/acme/workspaces/3/roles',
    api: `${workspace}/roles`,
    item: role,
    button: 'Delete',
  },
  {
    path: '/orgs/acme/workspaces/3/teams',
    api: `${workspace}/teams`,
    item: team,
    button: 'Remove',
  },
  {
    path: '/orgs/acme/workspaces/3/users',
    api: `${workspace}/users`,
    item: member,
    button: 'Remove',
  },
]

describe('keyboard use of a list whose rows open a page', () => {
  beforeEach(() => {
    setAccessToken('test-token')
    server.use(
      setupStatusHandler(),
      sessionHandler(sessionFixture({ organizations: [organization] })),
      http.get(org, () => HttpResponse.json(organization)),
      http.get(workspace, () =>
        HttpResponse.json({ id: 3, owner_type: 'org', owner_id: 1, name: 'Analytics' }),
      ),
      http.get(`${org}/permissions`, () =>
        HttpResponse.json({
          permissions: [],
          permission_details: [],
          scope_map: { org: [], workspace: [], environment: [], connection: [] },
          scope_details: { org: [], workspace: [], environment: [], connection: [] },
        }),
      ),
      http.get(`${org}/permissions/effective`, () =>
        HttpResponse.json({
          resource_type: 'org',
          resource_id: 1,
          permissions: ['org:read', 'org:write', 'ws:read', 'policy:read', 'policy:modify'],
        }),
      ),
      // What the opened page and the other lists read; not part of this test.
      http.get('/api/v1/*', () => HttpResponse.json(list())),
    )
  })

  describe.each(lists)('$path', ({ path, api, item, button }) => {
    beforeEach(() => {
      server.use(http.get(api, () => HttpResponse.json(list(item))))
    })

    it.each(['{Enter}', ' '])('opens the confirmation with "%s" on its button', async (key) => {
      const { router, user } = await renderRoute(path)

      const trigger = await screen.findByRole('button', { name: button })
      trigger.focus()
      await user.keyboard(key)

      expect(await screen.findByRole('alertdialog')).toBeInTheDocument()
      expect(router.state.location.pathname).toBe(path)
    })

    it('opens the page with Enter on the row', async () => {
      const { router, user } = await renderRoute(path)

      const trigger = await screen.findByRole('button', { name: button })
      trigger.closest<HTMLElement>('[role="link"]')?.focus()
      await user.keyboard('{Enter}')

      await waitFor(() => expect(router.state.location.pathname).not.toBe(path))
    })
  })
})
