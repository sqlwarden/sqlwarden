import { screen } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import { setAccessToken, clearAccessToken } from '#/lib/auth/access-token'
import { editionCapabilitiesFixture, sessionFixture } from '#/test/fixtures'
import {
  apiErrorHandler,
  editionCapabilitiesHandler,
  sessionHandler,
  setupStatusHandler,
} from '#/test/handlers'
import { renderRoute } from '#/test/render'
import { server } from '#/test/server'

describe('enterprise catch-all route', () => {
  beforeEach(() => {
    setAccessToken('test-token')
    server.use(setupStatusHandler(), sessionHandler(sessionFixture()))
  })

  it('renders the locked page for a catalog feature that is not available', async () => {
    server.use(editionCapabilitiesHandler(editionCapabilitiesFixture('upgrade')))
    await renderRoute('/ee/audit.tamper_evidence')

    expect(await screen.findByText('Tamper-evident audit')).toBeInTheDocument()
    expect(screen.getByText('This feature is part of SQLWarden Enterprise.')).toBeInTheDocument()
  })

  it('renders not found for an available feature without a registered page', async () => {
    server.use(editionCapabilitiesHandler(editionCapabilitiesFixture('available')))
    await renderRoute('/ee/audit.tamper_evidence')

    expect(await screen.findByText('Page not found')).toBeInTheDocument()
  })

  it('renders not found for an unknown path', async () => {
    server.use(editionCapabilitiesHandler(editionCapabilitiesFixture('upgrade')))
    await renderRoute('/ee/nope')

    expect(await screen.findByText('Page not found')).toBeInTheDocument()
  })

  it('renders an error state when capabilities fail to load', async () => {
    server.use(apiErrorHandler('get', '/api/v1/instance/capabilities', 500, 'boom'))
    await renderRoute('/ee/audit.tamper_evidence')

    expect(await screen.findByText('Unable to load edition features')).toBeInTheDocument()
  })

  it('sends an unauthenticated visitor to login', async () => {
    clearAccessToken()
    server.use(editionCapabilitiesHandler())
    const { router } = await renderRoute('/ee/audit.tamper_evidence')

    await screen.findByRole('heading', { name: 'Sign in' })
    expect(router.state.location.pathname).toBe('/login')
  })
})
