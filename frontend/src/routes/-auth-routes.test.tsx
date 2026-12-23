import { screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { http, HttpResponse } from 'msw'
import { getAccessToken, setAccessToken } from '#/lib/auth/access-token'
import { renderRoute } from '#/test/render'
import { server } from '#/test/server'
import { setupStatusHandler } from '#/test/handlers'
import { organizationFixture, sessionFixture, setupStatusFixture } from '#/test/fixtures'

function stubLocationReplace() {
  const replace = vi.fn()
  vi.stubGlobal('location', { ...window.location, replace })
  return replace
}

const originalLocation = window.location

afterEach(() => {
  vi.stubGlobal('location', originalLocation)
})

describe('authentication route behavior', () => {
  it('renders the login form for a configured instance', async () => {
    server.use(setupStatusHandler())

    await renderRoute('/login')

    expect(await screen.findByRole('heading', { name: 'Sign in' })).toBeInTheDocument()
    expect(screen.getByRole('textbox')).toHaveAttribute('type', 'email')
    expect(document.querySelector('input[type="password"]')).toBeInTheDocument()
    expect(document.title).toBe('Sign in | SQLWarden')
  })

  it('redirects an unconfigured instance from login to setup', async () => {
    server.use(setupStatusHandler(setupStatusFixture({ configured: false })))

    await renderRoute('/login')

    expect(
      await screen.findByRole('heading', { name: 'Create your instance administrator account' }),
    ).toBeInTheDocument()
    expect(document.title).toBe('Setup | SQLWarden')
  })

  it('validates setup and derives an organization slug', async () => {
    server.use(setupStatusHandler(setupStatusFixture({ configured: false })))
    const { user } = await renderRoute('/setup')

    await user.click(await screen.findByRole('button', { name: 'Continue' }))
    expect(screen.getByText('Name is required.')).toBeInTheDocument()

    await user.type(screen.getByPlaceholderText('Alex Ward'), 'Alex Ward')
    await user.type(screen.getByPlaceholderText('admin@organization.com'), 'alex@example.com')
    await user.type(screen.getByPlaceholderText('Minimum 8 characters'), 'password123')
    await user.type(screen.getByPlaceholderText('Repeat password'), 'password123')
    await user.click(screen.getByRole('button', { name: 'Continue' }))

    await user.click(await screen.findByRole('button', { name: 'Continue' }))
    expect(screen.getByText('Organization name is required.')).toBeInTheDocument()

    await user.type(screen.getByPlaceholderText('Acme Cloud'), 'Example Platform')
    expect(screen.getByPlaceholderText('acme-cloud')).toHaveValue('example-platform')
  })

  it('returns to the administrator account step via Back without losing entered values', async () => {
    server.use(setupStatusHandler(setupStatusFixture({ configured: false })))
    const { user } = await renderRoute('/setup')

    await user.type(await screen.findByPlaceholderText('Alex Ward'), 'Alex Ward')
    await user.type(screen.getByPlaceholderText('admin@organization.com'), 'alex@example.com')
    await user.type(screen.getByPlaceholderText('Minimum 8 characters'), 'password123')
    await user.type(screen.getByPlaceholderText('Repeat password'), 'password123')
    await user.click(screen.getByRole('button', { name: 'Continue' }))

    expect(
      await screen.findByRole('heading', { name: 'Create your organization' }),
    ).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Back' }))

    expect(
      await screen.findByRole('heading', { name: 'Create your instance administrator account' }),
    ).toBeInTheDocument()
    expect(screen.getByPlaceholderText('Alex Ward')).toHaveValue('Alex Ward')
  })

  it('sets up with a single button when setup requires no input', async () => {
    let body: unknown
    server.use(
      setupStatusHandler(setupStatusFixture({ configured: false, setup_requires_input: false })),
      http.post('/api/setup', async ({ request }) => {
        body = await request.json()
        return HttpResponse.json({
          account: { id: 1, email: 'local@sqlwarden.local', name: 'Local', is_active: true },
          access_token: 'local-token',
          organization: { id: 1, slug: 'local', name: 'Local', created_at: '', updated_at: '' },
        })
      }),
    )
    const { router, user } = await renderRoute('/setup')

    const button = await screen.findByRole('button', { name: 'Set up SQLWarden' })
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
    expect(document.querySelector('input[type="password"]')).not.toBeInTheDocument()
    await user.click(button)

    await waitFor(() => expect(body).toEqual({}))
    await waitFor(() => expect(localStorage.getItem('sqlwarden.access_token')).toBe('local-token'))
    await waitFor(() => expect(router.state.location.pathname).toBe('/'))
  })

  it('redirects an account with one organization straight to that organization', async () => {
    setAccessToken('existing-token')
    server.use(
      setupStatusHandler(),
      http.get('/api/v1/session', () =>
        HttpResponse.json(
          sessionFixture({ organizations: [organizationFixture({ slug: 'acme' })] }),
        ),
      ),
    )
    const { router } = await renderRoute('/')

    await waitFor(() => expect(router.state.location.pathname).toBe('/ide/acme'))
  })

  it('shows the organization picker when the account has several organizations', async () => {
    setAccessToken('existing-token')
    server.use(
      setupStatusHandler(),
      http.get('/api/v1/session', () =>
        HttpResponse.json(
          sessionFixture({
            organizations: [
              organizationFixture({ id: 1, slug: 'acme', name: 'Acme Cloud' }),
              organizationFixture({ id: 2, slug: 'globex', name: 'Globex' }),
            ],
          }),
        ),
      ),
      http.get('/api/v1/account/orgs', () =>
        HttpResponse.json({
          items: [
            organizationFixture({ id: 1, slug: 'acme', name: 'Acme Cloud' }),
            organizationFixture({ id: 2, slug: 'globex', name: 'Globex' }),
          ],
          page: 1,
          page_size: 50,
          total: 2,
        }),
      ),
    )
    const { router } = await renderRoute('/')

    expect(await screen.findByText('Globex')).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/')
  })

  it('submits credentials and redirects after login', async () => {
    server.use(
      setupStatusHandler(),
      http.post('/api/v1/auth/login', () => HttpResponse.json({ access_token: 'new-token' })),
      http.get('/api/v1/session', () =>
        HttpResponse.json({
          account: { id: 1, email: 'alex@example.com', name: 'Alex Ward', is_active: true },
          organizations: [],
          is_instance_admin: false,
        }),
      ),
      http.get('/api/v1/account/orgs', () =>
        HttpResponse.json({ items: [], page: 1, page_size: 50, total: 0 }),
      ),
    )
    const { router, user } = await renderRoute('/login')

    await user.type(await screen.findByRole('textbox'), 'alex@example.com')
    const password = document.querySelector<HTMLInputElement>('input[type="password"]')
    expect(password).not.toBeNull()
    await user.type(password!, 'password123')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))

    await waitFor(() => expect(router.state.location.pathname).toBe('/'))
    expect(localStorage.getItem('sqlwarden.access_token')).toBe('new-token')
  })

  it('returns to the complete internal URL after login', async () => {
    server.use(
      setupStatusHandler(),
      http.post('/api/v1/auth/login', () => HttpResponse.json({ access_token: 'new-token' })),
      http.get('/api/v1/session', () =>
        HttpResponse.json({
          account: { id: 1, email: 'alex@example.com', name: 'Alex Ward', is_active: true },
          organizations: [],
          is_instance_admin: false,
        }),
      ),
      http.get('/api/v1/account', () =>
        HttpResponse.json({
          id: 1,
          email: 'alex@example.com',
          name: 'Alex Ward',
          is_active: true,
          created_at: '',
          updated_at: '',
        }),
      ),
    )
    const redirect = '/settings/account?section=password#password'
    const { router, user } = await renderRoute(`/login?redirect=${encodeURIComponent(redirect)}`)

    await user.type(await screen.findByRole('textbox'), 'alex@example.com')
    await user.type(document.querySelector<HTMLInputElement>('input[type="password"]')!, 'secret')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))

    await waitFor(() => expect(router.state.location.href).toBe(redirect))
    expect(localStorage.getItem('sqlwarden.access_token')).toBe('new-token')
  })

  it('signs out of the organization picker even when the logout request fails', async () => {
    setAccessToken('existing-token')
    const organizations = [
      organizationFixture({ id: 1, slug: 'acme', name: 'Acme Cloud' }),
      organizationFixture({ id: 2, slug: 'globex', name: 'Globex' }),
    ]
    server.use(
      setupStatusHandler(),
      http.get('/api/v1/session', () => HttpResponse.json(sessionFixture({ organizations }))),
      http.get('/api/v1/account/orgs', () =>
        HttpResponse.json({ items: organizations, page: 1, page_size: 50, total: 2 }),
      ),
      http.get('/api/v1/orgs/:slug/permissions/effective', () =>
        HttpResponse.json({ permissions: [] }),
      ),
      http.post('/api/v1/auth/logout', () =>
        HttpResponse.json({ error: { message: 'Unavailable' } }, { status: 503 }),
      ),
    )
    const { queryClient, router, user } = await renderRoute('/')
    queryClient.setQueryData(['permissions', 'acme'], ['org:read'])

    await user.click(await screen.findByRole('button', { name: 'Alex Ward' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Sign out' }))

    await waitFor(() => expect(router.state.location.pathname).toBe('/login'))
    expect(getAccessToken()).toBeNull()
    expect(queryClient.getQueryData(['permissions', 'acme'])).toBeUndefined()
  })

  it('redirects anonymous landing-page visits to login', async () => {
    server.use(setupStatusHandler())
    const { router } = await renderRoute('/')

    await waitFor(() => expect(router.state.location.pathname).toBe('/login'))
    expect(router.state.location.search).toEqual({ redirect: '/' })
  })

  it('preserves an anonymous deep link, including search and hash, for login', async () => {
    server.use(setupStatusHandler())
    const { router } = await renderRoute('/settings/api-tokens?status=active#token-list')

    await waitFor(() => expect(router.state.location.pathname).toBe('/login'))
    expect(router.state.location.search).toEqual({
      redirect: '/settings/api-tokens?status=active#token-list',
    })
  })

  it('redirects authenticated users away from login', async () => {
    setAccessToken('existing-token')
    server.use(
      setupStatusHandler(),
      http.get('/api/v1/session', () =>
        HttpResponse.json({
          account: { id: 1, email: 'alex@example.com', name: 'Alex Ward', is_active: true },
          organizations: [],
          is_instance_admin: false,
        }),
      ),
      http.get('/api/v1/account/orgs', () =>
        HttpResponse.json({ items: [], page: 1, page_size: 50, total: 0 }),
      ),
    )
    const { router } = await renderRoute('/login')

    await waitFor(() => expect(router.state.location.pathname).toBe('/'))
  })

  it('asks an existing invited account to sign in and preserves the invitation return path', async () => {
    server.use(
      http.get('/api/v1/invitations/existing-token', () =>
        HttpResponse.json({
          organization: { id: 4, slug: 'acme', name: 'Acme', created_at: '', updated_at: '' },
          email: 'invitee@example.com',
          expires_at: '2026-08-11T00:00:00Z',
          status: 'pending',
          account_exists: true,
          authenticated_as_invitee: false,
        }),
      ),
    )

    await renderRoute('/invitations/existing-token')

    expect(await screen.findByRole('heading', { name: 'Join Acme' })).toBeInTheDocument()
    expect(document.title).toBe('Acme invitation | SQLWarden')
    expect(screen.getByRole('button', { name: 'Sign in to accept' })).toHaveAttribute(
      'href',
      '/login?redirect=%2Finvitations%2Fexisting-token',
    )
  })

  it('treats an already accepted invitation as done instead of unavailable', async () => {
    server.use(
      http.get('/api/v1/invitations/accepted-token', () =>
        HttpResponse.json({
          organization: { id: 4, slug: 'acme', name: 'Acme', created_at: '', updated_at: '' },
          email: 'invitee@example.com',
          expires_at: '2026-08-11T00:00:00Z',
          status: 'accepted',
          account_exists: true,
          authenticated_as_invitee: false,
        }),
      ),
    )

    const replace = stubLocationReplace()
    await renderRoute('/invitations/accepted-token')

    expect(await screen.findByText('Invitation already accepted')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Sign in to accept' })).not.toBeInTheDocument()
    await waitFor(() =>
      expect(replace).toHaveBeenCalledWith('/login?redirect=%2Finvitations%2Faccepted-token'),
    )
  })

  it('keeps a different signed-in account on an accepted invitation', async () => {
    setAccessToken('other-account-token')
    server.use(
      setupStatusHandler(),
      http.get('/api/v1/session', () =>
        HttpResponse.json({
          account: { id: 2, email: 'sam@example.com', name: 'Sam Lee', is_active: true },
          organizations: [],
          is_instance_admin: false,
        }),
      ),
      http.get('/api/v1/invitations/accepted-token', () =>
        HttpResponse.json({
          organization: { id: 4, slug: 'acme', name: 'Acme', created_at: '', updated_at: '' },
          email: 'invitee@example.com',
          expires_at: '2026-08-11T00:00:00Z',
          status: 'accepted',
          account_exists: true,
          authenticated_as_invitee: false,
        }),
      ),
    )

    const replace = stubLocationReplace()
    await renderRoute('/invitations/accepted-token')

    expect(
      await screen.findByText(
        /accepted by invitee@example\.com\. You are signed in with a different account/,
      ),
    ).toBeInTheDocument()
    expect(replace).not.toHaveBeenCalled()
  })

  it('opens the organization for the invitee of an accepted invitation', async () => {
    setAccessToken('invitee-token')
    server.use(
      setupStatusHandler(),
      http.get('/api/v1/session', () =>
        HttpResponse.json({
          account: { id: 3, email: 'invitee@example.com', name: 'Invitee', is_active: true },
          organizations: [],
          is_instance_admin: false,
        }),
      ),
      http.get('/api/v1/invitations/accepted-token', () =>
        HttpResponse.json({
          organization: { id: 4, slug: 'acme', name: 'Acme', created_at: '', updated_at: '' },
          email: 'invitee@example.com',
          expires_at: '2026-08-11T00:00:00Z',
          status: 'accepted',
          account_exists: true,
          authenticated_as_invitee: true,
        }),
      ),
    )

    const replace = stubLocationReplace()
    await renderRoute('/invitations/accepted-token')

    await waitFor(() => expect(replace).toHaveBeenCalledWith('/orgs/acme'))
  })

  it('shows account creation fields for a new invited email', async () => {
    server.use(
      http.get('/api/v1/invitations/new-token', () =>
        HttpResponse.json({
          organization: { id: 4, slug: 'acme', name: 'Acme', created_at: '', updated_at: '' },
          email: 'new@example.com',
          expires_at: '2026-08-11T00:00:00Z',
          status: 'pending',
          account_exists: false,
          authenticated_as_invitee: false,
        }),
      ),
    )

    const { user } = await renderRoute('/invitations/new-token')

    expect(await screen.findByRole('heading', { name: 'Join Acme' })).toBeInTheDocument()
    const submit = screen.getByRole('button', { name: 'Create account and join' })
    expect(submit).toBeDisabled()
    await user.type(screen.getByLabelText('Name'), 'New Invitee')
    await user.type(screen.getByLabelText('Password'), 'securepass99')
    expect(submit).toBeEnabled()
  })
})
