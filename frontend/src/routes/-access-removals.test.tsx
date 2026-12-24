import { screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { setAccessToken } from '#/lib/auth/access-token'
import { connectionFixture, organizationFixture, sessionFixture } from '#/test/fixtures'
import { sessionHandler, setupStatusHandler } from '#/test/handlers'
import { renderRoute } from '#/test/render'
import { server } from '#/test/server'

const notice = 'Some database sessions are still open. SQLWarden is ending them.'
const createdAt = '2026-01-01T00:00:00Z'
const organization = organizationFixture({ slug: 'acme', name: 'Acme' })
const otherOrganization = organizationFixture({ id: 2, slug: 'globex', name: 'Globex' })
const org = '/api/v1/orgs/acme'
const workspace = `${org}/workspaces/3`

const account = { account_id: 7, email: 'ana@example.com', name: 'Ana' }
const team = { id: 5, org_id: 1, slug: 'data', name: 'Data', created_at: createdAt }
const orgBinding = {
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
const workspaceBinding = { ...orgBinding, resource_id: 3, resource_type: 'workspace' }

const list = (...items: object[]) => ({ items, page: 1, page_size: 10, total: items.length })

interface Removal {
  name: string
  page: string
  /** What the page reads, apart from the organization and the workspace themselves. */
  reads: Record<string, object>
  route: string
  /** The button that opens the confirmation and the one that confirms it. */
  buttons: [string, string]
  /** What the user must type to confirm. */
  typed?: string
  message: string
  /** Where the page goes after the removal; the same page when it is left out. */
  leavesTo?: string
}

const removals: Removal[] = [
  {
    name: 'organization',
    page: '/orgs/acme/settings/general?tab=danger',
    reads: {},
    route: org,
    buttons: ['Delete organization', 'Delete organization'],
    typed: 'acme',
    message: 'Organization deleted',
    leavesTo: '/',
  },
  {
    name: 'member',
    page: '/orgs/acme/users/7',
    reads: {
      [`${org}/members/7`]: { ...account, org_id: 1, role: 'Member', joined_at: createdAt },
    },
    route: `${org}/members/7`,
    buttons: ['Remove from organization', 'Remove from organization'],
    message: 'Member removed',
    leavesTo: '/orgs/acme/users',
  },
  {
    name: 'team',
    page: '/orgs/acme/teams/data',
    reads: { [`${org}/teams/data`]: team },
    route: `${org}/teams/data`,
    buttons: ['Delete team', 'Delete team'],
    message: 'Team deleted',
    leavesTo: '/orgs/acme/teams',
  },
  {
    name: 'team member, from the team',
    page: '/orgs/acme/teams/data',
    reads: { [`${org}/teams/data`]: team, [`${org}/teams/data/members`]: list(account) },
    route: `${org}/teams/data/members/7`,
    buttons: ['Remove', 'Remove'],
    message: 'Done',
  },
  {
    name: 'team member, from the member',
    page: '/orgs/acme/users/7',
    reads: {
      [`${org}/members/7`]: { ...account, org_id: 1, role: 'Member', joined_at: createdAt },
      [`${org}/members/7/teams`]: list(team),
    },
    route: `${org}/teams/data/members/7`,
    buttons: ['Remove', 'Remove'],
    message: 'Done',
  },
  {
    name: 'organization role assignment, from the list',
    page: '/orgs/acme/policies',
    reads: { [`${org}/policies`]: list(orgBinding) },
    route: `${org}/policies/9`,
    buttons: ['Revoke', 'Revoke'],
    message: 'Role assignment revoked',
  },
  {
    name: 'organization role assignment, from its page',
    page: '/orgs/acme/policies/9',
    reads: { [`${org}/policies/9`]: orgBinding },
    route: `${org}/policies/9`,
    buttons: ['Revoke', 'Revoke'],
    message: 'Role assignment revoked',
    leavesTo: '/orgs/acme/policies',
  },
  {
    name: 'workspace',
    page: '/orgs/acme/workspaces/3/settings',
    reads: {},
    route: workspace,
    buttons: ['Delete workspace', 'Delete workspace'],
    typed: 'Analytics',
    message: 'Workspace deleted',
    leavesTo: '/orgs/acme/workspaces',
  },
  {
    name: 'workspace member',
    page: '/orgs/acme/workspaces/3/users',
    reads: { [`${workspace}/users`]: list({ ...account, workspace_id: 3, created_at: createdAt }) },
    route: `${workspace}/users/7`,
    buttons: ['Remove', 'Remove'],
    message: 'Workspace member removed',
  },
  {
    name: 'workspace team',
    page: '/orgs/acme/workspaces/3/teams',
    reads: {
      [`${workspace}/teams`]: list({
        workspace_id: 3,
        team_id: 5,
        slug: 'data',
        name: 'Data',
        member_count: 2,
        created_at: createdAt,
      }),
    },
    route: `${workspace}/teams/5`,
    buttons: ['Remove', 'Remove'],
    message: 'Team removed',
  },
  {
    name: 'connection',
    page: '/orgs/acme/workspaces/3/connections',
    reads: { [`${workspace}/connections`]: list(connectionFixture()) },
    route: `${workspace}/connections/7`,
    buttons: ['Delete', 'Delete'],
    message: 'Connection deleted',
  },
  {
    name: 'workspace role assignment, from the list',
    page: '/orgs/acme/workspaces/3/policies',
    reads: { [`${workspace}/policies`]: list(workspaceBinding) },
    route: `${workspace}/policies/9`,
    buttons: ['Revoke', 'Revoke'],
    message: 'Role assignment revoked',
  },
  {
    name: 'workspace role assignment, from its page',
    page: '/orgs/acme/workspaces/3/policies/9',
    reads: { [`${workspace}/policies/9`]: workspaceBinding },
    route: `${workspace}/policies/9`,
    buttons: ['Revoke', 'Revoke'],
    message: 'Role assignment revoked',
    leavesTo: '/orgs/acme/workspaces/3/policies',
  },
]

/** Opens the page of a removal, confirms it and waits for its message. */
async function remove(removal: Removal, answer: () => Response) {
  server.use(
    ...Object.entries(removal.reads).map(([path, body]) =>
      http.get(path, () => HttpResponse.json(body)),
    ),
    http.delete(removal.route, answer),
  )
  const { router, user } = await renderRoute(removal.page)
  const [open, confirm] = removal.buttons
  await user.click(await screen.findByRole('button', { name: open }))
  const dialog = await screen.findByRole('alertdialog')
  if (removal.typed) await user.type(within(dialog).getByRole('textbox'), removal.typed)
  await user.click(within(dialog).getByRole('button', { name: confirm }))

  const message = await screen.findByText(removal.message)
  if (removal.leavesTo) {
    await waitFor(() => expect(router.state.resolvedLocation?.pathname).toBe(removal.leavesTo))
  }
  return message.closest<HTMLElement>('[data-sonner-toast]')
}

describe('removals that can end database sessions', () => {
  beforeEach(() => {
    setAccessToken('test-token')
    server.use(
      setupStatusHandler(),
      // With one organization, the start page opens its editor at once.
      sessionHandler(sessionFixture({ organizations: [organization, otherOrganization] })),
      http.get(org, () => HttpResponse.json(organization)),
      http.get(workspace, () =>
        HttpResponse.json({ id: 3, owner_type: 'org', owner_id: 1, name: 'Analytics' }),
      ),
      http.get(`${org}/permissions/effective`, ({ request }) => {
        const type = new URL(request.url).searchParams.get('resource_type')
        return HttpResponse.json({
          resource_type: type,
          resource_id: type === 'org' ? 1 : 3,
          permissions: [
            'org:read',
            'org:write',
            'org:delete',
            'ws:read',
            'ws:delete',
            'policy:read',
            'policy:modify',
            'conn:read',
            'conn:delete',
          ],
        })
      }),
      // Lists that a page also reads but that this test does not depend on.
      http.get('/api/v1/*', () => HttpResponse.json(list())),
    )
  })

  it.each(removals)('say when some are still open: $name', async (removal) => {
    const toast = await remove(removal, () =>
      HttpResponse.json({ session_revocation: { status: 'pending' } }, { status: 202 }),
    )
    expect(toast).toHaveTextContent(notice)
    expect(toast).toBeInTheDocument()
  })

  it.each(removals)('say nothing more when all are closed: $name', async (removal) => {
    const toast = await remove(removal, () => new HttpResponse(null, { status: 204 }))
    expect(toast).toHaveTextContent(new RegExp(`^${removal.message}$`))
    expect(screen.queryByText(notice)).not.toBeInTheDocument()
  })
})
