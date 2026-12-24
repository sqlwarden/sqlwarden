import { screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { expect, it } from 'vitest'
import { setAccessToken } from '#/lib/auth/access-token'
import { organizationFixture, sessionFixture } from '#/test/fixtures'
import { sessionHandler, setupStatusHandler } from '#/test/handlers'
import { renderRoute } from '#/test/render'
import { server } from '#/test/server'

const createdAt = '2026-01-01T00:00:00Z'
const organization = organizationFixture({ slug: 'acme', name: 'Acme' })
const org = '/api/v1/orgs/acme'
const list = (...items: object[]) => ({ items, page: 1, page_size: 10, total: items.length })

it('lists the members of the team that an organization role is assigned to', async () => {
  setAccessToken('test-token')
  server.use(
    setupStatusHandler(),
    sessionHandler(sessionFixture({ organizations: [organization] })),
    http.get(org, () => HttpResponse.json(organization)),
    http.get(`${org}/permissions/effective`, () =>
      HttpResponse.json({
        resource_type: 'org',
        resource_id: 1,
        permissions: ['org:read', 'policy:read'],
      }),
    ),
    http.get(`${org}/permissions`, () =>
      HttpResponse.json({ permissions: [], permission_details: [] }),
    ),
    http.get(`${org}/policies/9`, () =>
      HttpResponse.json({
        binding_kind: 'role',
        binding_id: 9,
        subject_id: 5,
        subject_type: 'team',
        subject_name: 'Data',
        resource_id: 1,
        resource_type: 'org',
        resource_name: 'Acme',
        role_id: 4,
        role_name: 'Analyst',
        created_at: createdAt,
      }),
    ),
    http.get(`${org}/roles/4`, () =>
      HttpResponse.json({ id: 4, name: 'Analyst', scope_type: 'org', permissions: [] }),
    ),
    http.get(`${org}/teams`, () =>
      HttpResponse.json(
        list({ id: 5, org_id: 1, slug: 'data-team', name: 'Data', created_at: createdAt }),
      ),
    ),
    // Like the server, which finds a team only by its slug.
    http.get(`${org}/teams/:slug/members`, ({ params }) =>
      params.slug === 'data-team'
        ? HttpResponse.json(list({ account_id: 7, email: 'ana@example.com', name: 'Ana' }))
        : HttpResponse.json(
            { error: { code: 'not_found', message: 'The requested resource could not be found.' } },
            { status: 404 },
          ),
    ),
  )
  await renderRoute('/orgs/acme/policies/9')

  expect(await screen.findByText('ana@example.com')).toBeInTheDocument()
  expect(screen.queryByText('Could not load team members.')).not.toBeInTheDocument()
})
