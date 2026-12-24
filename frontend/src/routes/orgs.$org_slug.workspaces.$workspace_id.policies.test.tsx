import { screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { setAccessToken } from '#/lib/auth/access-token'
import { organizationFixture, sessionFixture } from '#/test/fixtures'
import { createGate } from '#/test/gate'
import { sessionHandler, setupStatusHandler } from '#/test/handlers'
import { renderRoute } from '#/test/render'
import { server } from '#/test/server'

const organization = organizationFixture({ slug: 'acme', name: 'Acme' })
const workspacePath = '/api/v1/orgs/acme/workspaces/1'

describe('workspace role assignments route', () => {
  beforeEach(() => {
    setAccessToken('test-token')
    server.use(
      setupStatusHandler(),
      sessionHandler(sessionFixture({ organizations: [organization] })),
      http.get('/api/v1/orgs/acme', () => HttpResponse.json(organization)),
      http.get('/api/v1/orgs/acme/permissions/effective', () =>
        HttpResponse.json({
          resource_type: 'workspace',
          resource_id: 1,
          permissions: ['ws:read', 'policy:read', 'policy:modify'],
        }),
      ),
      http.get(workspacePath, () =>
        HttpResponse.json({ id: 1, owner_type: 'org', owner_id: 1, name: 'Analytics' }),
      ),
      http.get(`${workspacePath}/policies`, () =>
        HttpResponse.json({
          items: [
            {
              binding_kind: 'role',
              binding_id: 9,
              subject_id: 1,
              subject_type: 'workspace_members',
              subject_name: '',
              resource_id: 1,
              resource_type: 'workspace',
              resource_name: 'Analytics',
              role_id: 4,
              role_name: 'Analyst',
              created_at: '2026-01-01T00:00:00Z',
            },
          ],
          page: 1,
          page_size: 10,
          total: 1,
        }),
      ),
      http.get(`${workspacePath}/roles`, () =>
        HttpResponse.json({ items: [], page: 1, page_size: 100, total: 0 }),
      ),
      http.get('/api/v1/orgs/acme/members', () =>
        HttpResponse.json({ items: [], page: 1, page_size: 20, total: 0 }),
      ),
    )
  })

  it('names who holds a role and confirms before revoking the assignment', async () => {
    const { user } = await renderRoute('/orgs/acme/workspaces/1/policies')

    expect(await screen.findByRole('heading', { name: 'Role assignments' })).toBeInTheDocument()
    expect(await screen.findByText('1 role assignment in this workspace')).toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: 'Assigned to' })).toBeInTheDocument()

    await user.click(await screen.findByRole('button', { name: 'Revoke' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Revoke role assignment?' })
    expect(dialog).toHaveTextContent(
      'This removes the Analyst role assignment from All workspace members.',
    )
  })

  it.each([
    [
      'All members',
      'The selected role will be granted to all current and future members of this organization.',
    ],
    [
      'All workspace members',
      'The selected role will be granted to all workspace members, including members added through a team.',
    ],
  ])('explains who receives a role assigned to %s', async (option, explanation) => {
    const { user } = await renderRoute('/orgs/acme/workspaces/1/policies')

    await user.click(await screen.findByRole('button', { name: 'Assign role' }))
    const dialog = await screen.findByRole('dialog', { name: 'Assign role' })
    await user.click(within(dialog).getByRole('combobox', { name: 'Assign to' }))
    await user.click(await screen.findByRole('option', { name: option }))

    expect(
      await within(dialog).findByText((_, element) => element?.textContent === explanation, {
        selector: 'p',
      }),
    ).toBeInTheDocument()
  })
})

const createdAt = '2026-01-01T00:00:00Z'
const listPath = '/orgs/acme/workspaces/1/policies'
const page = (...items: object[]) => ({ items, page: 1, page_size: 10, total: items.length })
const assignment = {
  binding_kind: 'role',
  binding_id: 9,
  subject_id: 5,
  subject_type: 'team',
  subject_name: 'Data',
  resource_id: 1,
  resource_type: 'workspace',
  resource_name: 'Analytics',
  role_id: 4,
  role_name: 'Analyst',
  created_at: createdAt,
}
const role = {
  id: 4,
  name: 'Analyst',
  scope_type: 'workspace',
  is_builtin: false,
  permissions: ['ws:read'],
  created_at: createdAt,
}
const viewWorkspace = {
  key: 'ws:read',
  label: 'View workspace',
  description: 'Open the workspace.',
  group: 'Workspace',
}
const team = { id: 5, org_id: 1, slug: 'data-team', name: 'Data', created_at: createdAt }
const otherTeam = { id: 6, org_id: 1, slug: '5', name: 'Data science', created_at: createdAt }
const notFound = () =>
  HttpResponse.json(
    { error: { code: 'not_found', message: 'The requested resource could not be found.' } },
    { status: 404 },
  )

function allow(...permissions: string[]) {
  server.use(
    http.get('/api/v1/orgs/acme/permissions/effective', () =>
      HttpResponse.json({ resource_type: 'workspace', resource_id: 1, permissions }),
    ),
  )
}

describe('page of a workspace role assignment', () => {
  /** Answers like the server: once revoked, the assignment is gone. */
  let revoked: boolean

  beforeEach(() => {
    revoked = false
    setAccessToken('test-token')
    allow('org:read', 'ws:read', 'policy:read', 'policy:modify')
    server.use(
      setupStatusHandler(),
      sessionHandler(sessionFixture({ organizations: [organization] })),
      http.get('/api/v1/orgs/acme', () => HttpResponse.json(organization)),
      http.get('/api/v1/orgs/acme/permissions', () =>
        HttpResponse.json({ permissions: ['ws:read'], permission_details: [viewWorkspace] }),
      ),
      http.get(workspacePath, () =>
        HttpResponse.json({ id: 1, owner_type: 'org', owner_id: 1, name: 'Analytics' }),
      ),
      http.get(`${workspacePath}/policies`, () =>
        HttpResponse.json(revoked ? page() : page(assignment)),
      ),
      http.get(`${workspacePath}/policies/9`, () =>
        revoked ? notFound() : HttpResponse.json(assignment),
      ),
      http.delete(`${workspacePath}/policies/9`, () => {
        if (revoked) return notFound()
        revoked = true
        return new HttpResponse(null, { status: 204 })
      }),
      http.get(`${workspacePath}/roles/4`, () => HttpResponse.json(role)),
      http.get('/api/v1/orgs/acme/teams', () => HttpResponse.json(page(otherTeam, team))),
      http.get('/api/v1/orgs/acme/teams/:slug/members', ({ params }) =>
        params.slug === team.slug
          ? HttpResponse.json(page({ account_id: 7, email: 'ana@example.com', name: 'Ana' }))
          : HttpResponse.json(page({ account_id: 8, email: 'ben@example.com', name: 'Ben' })),
      ),
    )
  })

  it('opens from the list, shows the assignment and leads back', async () => {
    const { router, user } = await renderRoute(listPath)

    await user.click(await screen.findByText('Data'))

    expect(await screen.findByRole('heading', { name: 'Data → Analyst' })).toBeInTheDocument()
    expect(router.state.location.pathname).toBe(`${listPath}/9`)
    expect(screen.queryByRole('heading', { name: 'Role assignments' })).not.toBeInTheDocument()

    const breadcrumb = screen.getByRole('navigation', { name: 'breadcrumb' })
    await user.click(within(breadcrumb).getByRole('link', { name: 'Role assignments' }))
    expect(await screen.findByRole('heading', { name: 'Role assignments' })).toBeInTheDocument()
  })

  it('opens from its address and lists the members of the assigned team', async () => {
    await renderRoute(`${listPath}/9`)

    expect(await screen.findByRole('heading', { name: 'Data → Analyst' })).toBeInTheDocument()
    expect(await screen.findByText('ana@example.com')).toBeInTheDocument()
    expect(screen.queryByText('ben@example.com')).not.toBeInTheDocument()
    expect(await screen.findByText('View workspace')).toBeInTheDocument()
  })

  it('makes no statement about the assignment while it loads', async () => {
    const gate = createGate()
    server.use(
      http.get(`${workspacePath}/policies/9`, async () => {
        await gate.opened
        return HttpResponse.json(assignment)
      }),
    )
    await renderRoute(`${listPath}/9`)

    expect(await screen.findByRole('button', { name: 'Revoke' })).toBeDisabled()
    expect(screen.getByRole('heading', { name: 'Role assignment #9' })).toBeInTheDocument()
    expect(screen.queryByText('This role assignment has no role.')).not.toBeInTheDocument()

    gate.open()
    expect(await screen.findByRole('heading', { name: 'Data → Analyst' })).toBeInTheDocument()
  })

  it('says when the account may not view it', async () => {
    allow('ws:read', 'policy:modify')
    await renderRoute(`${listPath}/9`)

    expect(
      await screen.findByText('You do not have permission to view this role assignment.'),
    ).toBeInTheDocument()
    expect(screen.queryByText('This role assignment has no role.')).not.toBeInTheDocument()
    expect(screen.queryByText(/^Role assignment granting/)).not.toBeInTheDocument()
  })

  it('says when it does not exist', async () => {
    revoked = true
    await renderRoute(`${listPath}/9`)

    expect(await screen.findByText('Role assignment not found.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Revoke' })).not.toBeInTheDocument()
    expect(screen.queryByText('This role assignment has no role.')).not.toBeInTheDocument()
    expect(screen.queryByText(/^Role assignment granting/)).not.toBeInTheDocument()
  })

  it('says when the permissions of the role cannot be loaded', async () => {
    server.use(http.get(`${workspacePath}/roles/4`, notFound))
    await renderRoute(`${listPath}/9`)

    expect(await screen.findByText('Could not load role permissions.')).toBeInTheDocument()
  })

  it('hides the revoke button without the permission to revoke', async () => {
    allow('ws:read', 'policy:read')
    await renderRoute(`${listPath}/9`)

    expect(await screen.findByRole('heading', { name: 'Data → Analyst' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Revoke' })).not.toBeInTheDocument()
  })

  it('returns to the refreshed list after a revoke, without a false error', async () => {
    const { router, user } = await renderRoute(`${listPath}/9`)
    await screen.findByRole('heading', { name: 'Data → Analyst' })

    await user.click(screen.getByRole('button', { name: 'Revoke' }))
    const dialog = await screen.findByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: 'Revoke' }))

    expect(await screen.findByText('No role assignments found.')).toBeInTheDocument()
    expect(router.state.location.pathname).toBe(listPath)
    expect(screen.getByText('Role assignment revoked')).toBeInTheDocument()
    expect(screen.queryByText(/could not be found/)).not.toBeInTheDocument()
  })

  it('stays on the list when the assignment is revoked there', async () => {
    const { router, user } = await renderRoute(listPath)

    await user.click(await screen.findByRole('button', { name: 'Revoke' }))
    const dialog = await screen.findByRole('alertdialog')
    await user.click(within(dialog).getByText('Revoke role assignment?'))
    expect(router.state.location.pathname).toBe(listPath)
    await user.click(within(dialog).getByRole('button', { name: 'Revoke' }))

    expect(await screen.findByText('No role assignments found.')).toBeInTheDocument()
    expect(router.state.location.pathname).toBe(listPath)
  })

  it('can be revoked from the list with the keyboard', async () => {
    const { router, user } = await renderRoute(listPath)

    const trigger = await screen.findByRole('button', { name: 'Revoke' })
    trigger.focus()
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('alertdialog')
    const cancel = within(dialog).getByRole('button', { name: 'Cancel' })
    cancel.focus()
    await user.keyboard('{Enter}')
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())

    expect(trigger).toHaveFocus()
    expect(revoked).toBe(false)
    expect(router.state.location.pathname).toBe(listPath)
  })
})
