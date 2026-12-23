import { screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { setAccessToken } from '#/lib/auth/access-token'
import { accountFixture, organizationFixture, sessionFixture } from '#/test/fixtures'
import { createGate } from '#/test/gate'
import { setupStatusHandler } from '#/test/handlers'
import { renderRoute } from '#/test/render'
import { server } from '#/test/server'

const createdAt = '2026-01-01T00:00:00Z'
const org = '/api/v1/orgs/acme'
const acme = organizationFixture({ id: 1, slug: 'acme', name: 'Acme' })
const globex = organizationFixture({ id: 2, slug: 'globex', name: 'Globex' })
const initech = organizationFixture({ id: 3, slug: 'initech', name: 'Initech' })
const ana = { account_id: 1, email: 'ana@example.com', name: 'Ana', role: 'Owner' }
const ben = { account_id: 7, email: 'ben@example.com', name: 'Ben', role: '' }
const team = { id: 5, org_id: 1, slug: 'data', name: 'Data', created_at: createdAt }
const lastOwner = 'Cannot remove the last owner of an organization.'

const list = (items: object[]) => ({ items, page: 1, page_size: 10, total: items.length })
const failure = (status: number, code: string, message: string) =>
  HttpResponse.json({ error: { code, message } }, { status })

/** What the server holds. A removal changes it, so a page that reads too much gets a 404. */
let members: (typeof ben)[]
let teams: (typeof team)[]
let organizations: (typeof acme)[]
let requests: string[]

function allow(...permissions: string[]) {
  server.use(
    http.get(`${org}/permissions/effective`, () =>
      HttpResponse.json({ resource_type: 'org', resource_id: 1, permissions }),
    ),
  )
}

beforeEach(() => {
  members = [ana, ben]
  teams = [team]
  organizations = [acme, globex, initech]
  requests = []
  setAccessToken('test-token')
  server.use(
    setupStatusHandler(),
    http.get('/api/v1/session', () =>
      HttpResponse.json(
        sessionFixture({ account: accountFixture({ id: 1, name: 'Ana' }), organizations }),
      ),
    ),
    http.get('/api/v1/account/orgs', () => HttpResponse.json(list(organizations))),
    http.get(org, () => HttpResponse.json(acme)),
    http.get(`${org}/members`, () => HttpResponse.json(list(members))),
    http.get(`${org}/members/:id`, ({ params }) => {
      requests.push(`GET member ${String(params.id)}`)
      const member = members.find((item) => String(item.account_id) === params.id)
      return member
        ? HttpResponse.json({ ...member, org_id: 1, joined_at: createdAt })
        : failure(404, 'not_found', 'The requested resource could not be found.')
    }),
    http.get(`${org}/members/:id/teams`, () => HttpResponse.json(list([]))),
    http.delete(`${org}/members/:id`, ({ params }) => {
      requests.push(`DELETE member ${String(params.id)}`)
      members = members.filter((item) => String(item.account_id) !== params.id)
      if (params.id === '1') organizations = organizations.filter((item) => item !== acme)
      return new HttpResponse(null, { status: 204 })
    }),
    http.get(`${org}/invitations`, () => HttpResponse.json(list([]))),
    http.get(`${org}/teams`, () => HttpResponse.json(list(teams))),
    http.get(`${org}/teams/data`, () =>
      teams.length > 0
        ? HttpResponse.json(team)
        : failure(404, 'not_found', 'The requested resource could not be found.'),
    ),
    http.get(`${org}/teams/data/members`, () => HttpResponse.json(list([]))),
    http.delete(`${org}/teams/data`, () => {
      teams = []
      return new HttpResponse(null, { status: 204 })
    }),
  )
  allow('org:read', 'org:write')
})

type User = Awaited<ReturnType<typeof renderRoute>>['user']

async function openDialog(user: User, button: string) {
  await user.click(await screen.findByRole('button', { name: button }))
  return screen.findByRole('alertdialog')
}

async function confirm(user: User, button: string) {
  const dialog = await openDialog(user, button)
  await user.click(within(dialog).getByRole('button', { name: button }))
  return dialog
}

describe('removing a member', () => {
  it.each([
    ['member', '/orgs/acme/users/7', 'Ben', 'Remove from organization'],
    ['own', '/orgs/acme/users/1', 'Ana', 'Leave organization'],
    ['team', '/orgs/acme/teams/data', 'Data', 'Delete team'],
  ])('is not offered on the %s page without org:write', async (_, path, heading, button) => {
    allow('org:read')
    await renderRoute(path)

    expect(await screen.findByRole('heading', { name: heading })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: button })).not.toBeInTheDocument()
  })

  it('says what the member loses and that the account stays', async () => {
    const { user } = await renderRoute('/orgs/acme/users/7')
    const dialog = await openDialog(user, 'Remove from organization')

    expect(dialog).toHaveAccessibleName('Remove Ben from Acme?')
    expect(dialog).toHaveAccessibleDescription(/role assignments/i)
    expect(dialog).toHaveTextContent(/database sessions are closed/)
    expect(dialog).toHaveTextContent(/Private files are kept/)
    expect(dialog).toHaveTextContent("Ben's account is not deleted.")
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toHaveFocus()
  })

  it('returns to the refreshed list without a false error', async () => {
    const { router, user } = await renderRoute('/orgs/acme/users')
    await user.click(await screen.findByText('ben@example.com'))
    await confirm(user, 'Remove from organization')

    expect(await screen.findByText('Member removed')).toBeInTheDocument()
    expect(await screen.findByRole('heading', { name: 'Members' })).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByText('ben@example.com')).not.toBeInTheDocument())
    expect(screen.getByText('ana@example.com')).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/orgs/acme/users')
    expect(requests.at(-1)).toBe('DELETE member 7')
    expect(screen.queryByText(/could not be found/)).not.toBeInTheDocument()
  })

  it('shows why the server refuses to remove the last owner', async () => {
    server.use(http.delete(`${org}/members/7`, () => failure(422, 'validation_failed', lastOwner)))
    const { router, user } = await renderRoute('/orgs/acme/users/7')
    const dialog = await confirm(user, 'Remove from organization')

    expect(await within(dialog).findByRole('alert')).toHaveTextContent(lastOwner)
    expect(router.state.location.pathname).toBe('/orgs/acme/users/7')

    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    const reopened = await openDialog(user, 'Remove from organization')
    expect(within(reopened).queryByRole('alert')).not.toBeInTheDocument()
  })

  it('stays open and keeps focus while the server answers', async () => {
    const gate = createGate()
    server.use(
      http.delete(`${org}/members/7`, async () => {
        requests.push('DELETE member 7')
        await gate.opened
        return failure(422, 'validation_failed', lastOwner)
      }),
    )
    const { user } = await renderRoute('/orgs/acme/users/7')
    const dialog = await confirm(user, 'Remove from organization')

    const pending = await within(dialog).findByRole('button', { name: 'Removing...' })
    expect(pending).toHaveFocus()
    await user.keyboard('{Enter}{Escape}')
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()

    gate.open()
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(lastOwner)
    expect(requests.filter((request) => request.startsWith('DELETE'))).toHaveLength(1)
  })
})

describe('removing yourself', () => {
  it('says that you lose access', async () => {
    const { user } = await renderRoute('/orgs/acme/users/1')
    const dialog = await openDialog(user, 'Leave organization')

    expect(dialog).toHaveAccessibleName('Leave Acme?')
    expect(dialog).toHaveTextContent('You lose access to Acme')
    expect(dialog).toHaveTextContent(/invites you again/)
    expect(dialog).toHaveTextContent('Your account is not deleted.')
  })

  it('leaves the pages of the organization and forgets its data', async () => {
    const { queryClient, router, user } = await renderRoute('/orgs/acme/users/1')
    await confirm(user, 'Leave organization')

    expect(await screen.findByText('You left Acme')).toBeInTheDocument()
    expect(await screen.findByText('Globex')).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/')
    expect(screen.queryByText('Acme')).not.toBeInTheDocument()
    await waitFor(() => {
      const keys = queryClient.getQueryCache().getAll()
      expect(keys.filter((query) => query.queryKey[1] === 'acme')).toEqual([])
    })
    expect(requests.at(-1)).toBe('DELETE member 1')
  })

  it('does not open the editor of the organization when it was the only one', async () => {
    organizations = [acme]
    const { router, user } = await renderRoute('/orgs/acme/users/1')
    const visited: string[] = []
    router.subscribe('onBeforeLoad', ({ toLocation }) => visited.push(toLocation.pathname))
    await confirm(user, 'Leave organization')

    expect(await screen.findByText('No work areas found.')).toBeInTheDocument()
    expect(visited).toEqual(['/'])
  })
})

describe('deleting a team', () => {
  it('says what its members lose', async () => {
    const { user } = await renderRoute('/orgs/acme/teams/data')
    const dialog = await openDialog(user, 'Delete team')

    expect(dialog).toHaveAccessibleName('Delete the team Data?')
    expect(dialog).toHaveAccessibleDescription(/role assignments/i)
    expect(dialog).toHaveTextContent(/Team members stay in Acme/)
    expect(dialog).toHaveTextContent(/database sessions of all team members/)
  })

  it('returns to the refreshed list without a false error', async () => {
    const { router, user } = await renderRoute('/orgs/acme/teams')
    await user.click(await screen.findByText('@data'))
    await confirm(user, 'Delete team')

    expect(await screen.findByText('Team deleted')).toBeInTheDocument()
    await waitFor(() => expect(router.state.location.pathname).toBe('/orgs/acme/teams'))
    await waitFor(() => expect(screen.queryByText('@data')).not.toBeInTheDocument())
    expect(screen.queryByText(/could not be found/)).not.toBeInTheDocument()
  })

  it('shows why the server refuses', async () => {
    server.use(
      http.delete(`${org}/teams/data`, () => failure(403, 'forbidden', 'You may not do this.')),
    )
    const { user } = await renderRoute('/orgs/acme/teams/data')
    const dialog = await confirm(user, 'Delete team')

    expect(await within(dialog).findByRole('alert')).toHaveTextContent('You may not do this.')
  })
})
