import { screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { setAccessToken } from '#/lib/auth/access-token'
import { organizationFixture, sessionFixture } from '#/test/fixtures'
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
