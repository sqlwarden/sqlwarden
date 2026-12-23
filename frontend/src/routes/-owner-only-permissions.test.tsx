import { screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, expect, it } from 'vitest'
import { setAccessToken } from '#/lib/auth/access-token'
import type { PermissionDefinition, Role } from '#/lib/api/types'
import { organizationFixture, sessionFixture } from '#/test/fixtures'
import { sessionHandler, setupStatusHandler } from '#/test/handlers'
import { renderRoute } from '#/test/render'
import { server } from '#/test/server'

const org = '/api/v1/orgs/acme'
const organization = organizationFixture({ slug: 'acme', name: 'Acme' })
const warning = 'This role includes permissions that only the built-in Owner role can have'
const list = (...items: object[]) => ({ items, page: 1, page_size: 10, total: items.length })

const definition = (key: string, label: string, owner_only?: boolean): PermissionDefinition => ({
  key,
  label,
  description: '',
  group: 'Organization',
  owner_only,
})
const details = [
  definition('org:read', 'View organization'),
  definition('org:delete', 'Delete organization', true),
  definition('org:transfer_ownership', 'Transfer ownership', true),
]
const role = (id: number, name: string, overrides: Partial<Role>): Role => ({
  id,
  org_id: 1,
  name,
  scope_type: 'org',
  is_builtin: false,
  is_assignable: true,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  ...overrides,
})
const helper = role(4, 'HR helper', { is_assignable: false, permissions: ['org:delete'] })
const reader = role(5, 'Reader', { permissions: ['org:read'] })
const owner = role(1, 'Owner', { is_builtin: true, permissions: details.map((item) => item.key) })

beforeEach(() => {
  setAccessToken('test-token')
  server.use(
    setupStatusHandler(),
    sessionHandler(sessionFixture({ organizations: [organization] })),
    http.get(org, () => HttpResponse.json(organization)),
    http.get(`${org}/permissions/effective`, () =>
      HttpResponse.json({
        resource_type: 'org',
        resource_id: 1,
        permissions: ['org:read', 'policy:read', 'policy:modify'],
      }),
    ),
    http.get(`${org}/permissions`, () =>
      HttpResponse.json({
        permissions: details.map((item) => item.key),
        permission_details: details,
        scope_details: { org: details },
      }),
    ),
    http.get(`${org}/roles`, () => HttpResponse.json(list(helper, owner, reader))),
    http.get(`${org}/roles/:id`, ({ params }) =>
      HttpResponse.json([helper, owner, reader].find((item) => String(item.id) === params.id)),
    ),
    http.get(`${org}/policies`, () => HttpResponse.json(list())),
    http.get(`${org}/members`, () => HttpResponse.json(list())),
  )
})

it('warns on a custom role with an owner-only permission and names the permission', async () => {
  await renderRoute('/orgs/acme/roles/4')

  const note = await screen.findByRole('note')
  expect(note).toHaveTextContent(warning)
  expect(note).toHaveTextContent('Included here: Delete organization.')
  expect(within(note).getByRole('link', { name: 'role assignments' })).toHaveAttribute(
    'href',
    '/orgs/acme/policies',
  )
})

it.each([
  ['the built-in Owner role', 1, 'Owner'],
  ['an ordinary custom role', 5, 'Reader'],
])('does not warn on %s', async (_, id, name) => {
  await renderRoute(`/orgs/acme/roles/${id}`)

  await screen.findByRole('heading', { name })
  expect(screen.queryByText(warning)).not.toBeInTheDocument()
})

it('does not offer owner-only permissions for a new role', async () => {
  const { user } = await renderRoute('/orgs/acme/roles')

  await user.click(await screen.findByRole('button', { name: 'Create' }))
  const locked = await screen.findByRole('checkbox', { name: /Transfer ownership/ })
  expect(locked).toHaveAttribute('aria-disabled', 'true')
  expect(locked).toHaveAccessibleName(/Only the built-in Owner role can include this permission\./)
  expect(screen.getByRole('checkbox', { name: /View organization/ })).not.toHaveAttribute(
    'aria-disabled',
    'true',
  )
})

it('lets an old role lose an owner-only permission but not gain one', async () => {
  const { user } = await renderRoute('/orgs/acme/roles/4')

  await user.click(await screen.findByRole('button', { name: 'Edit' }))
  const saved = await screen.findByRole('checkbox', { name: /Delete organization/ })
  expect(screen.getByRole('checkbox', { name: /Transfer ownership/ })).toHaveAttribute(
    'aria-disabled',
    'true',
  )
  expect(saved).toBeChecked()
  await user.click(saved)
  expect(saved).not.toBeChecked()
  // Not saved yet, so the change can be taken back.
  await user.click(saved)
  expect(saved).toBeChecked()
})

it('shows a role that cannot be assigned with the reason, and does not select it', async () => {
  const { user } = await renderRoute('/orgs/acme/policies')

  await user.click(await screen.findByRole('button', { name: 'Assign role' }))
  const picker = await screen.findByRole('combobox', { name: 'Select a role…' })
  await user.click(picker)
  const option = await screen.findByRole('option', { name: /HR helper/ })
  expect(option).toHaveAttribute('aria-disabled', 'true')
  expect(option).toHaveTextContent(
    'Cannot be assigned: it includes permissions that only the built-in Owner role can have.',
  )
  await user.click(option)
  expect(picker).toHaveTextContent('Select a role…')

  await user.click(screen.getByRole('option', { name: /^Owner/ }))
  expect(picker).toHaveTextContent('Owner')
})
