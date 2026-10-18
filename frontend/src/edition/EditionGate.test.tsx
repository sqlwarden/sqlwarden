import { screen, waitFor } from '@testing-library/react'
import { http } from 'msw'
import { describe, expect, it } from 'vitest'
import { editionCapabilitiesFixture } from '#/test/fixtures'
import { apiErrorHandler, editionCapabilitiesHandler } from '#/test/handlers'
import { renderWithProviders } from '#/test/render'
import { server } from '#/test/server'
import { EditionGate } from './EditionGate'

function renderGate(feature = 'audit.tamper_evidence') {
  return renderWithProviders(
    <EditionGate feature={feature}>
      <p>Gated content</p>
    </EditionGate>,
  )
}

describe('EditionGate', () => {
  it('shows a loading state while capabilities load', () => {
    server.use(
      http.get('/api/v1/instance/capabilities', () => new Promise<Response>(() => undefined)),
    )
    renderGate()

    expect(screen.getByRole('status')).toHaveTextContent('Loading')
    expect(screen.queryByText('Gated content')).not.toBeInTheDocument()
  })

  it('renders children when the feature is available', async () => {
    server.use(editionCapabilitiesHandler(editionCapabilitiesFixture('available')))
    renderGate()

    expect(await screen.findByText('Gated content')).toBeInTheDocument()
  })

  it.each([
    ['upgrade', 'This feature is part of SQLWarden Enterprise.'],
    ['unlicensed', 'Your Enterprise license does not include this feature.'],
  ] as const)('renders the locked page for state %s', async (state, message) => {
    server.use(editionCapabilitiesHandler(editionCapabilitiesFixture(state)))
    renderGate()

    expect(await screen.findByText('Tamper-evident audit')).toBeInTheDocument()
    expect(screen.getByText(message)).toBeInTheDocument()
    expect(screen.queryByText('Gated content')).not.toBeInTheDocument()
  })

  it('renders nothing for a feature missing from the catalog', async () => {
    server.use(editionCapabilitiesHandler(editionCapabilitiesFixture('available')))
    const { container } = renderGate('unknown.feature')

    await waitFor(() => expect(container).toBeEmptyDOMElement())
    expect(screen.queryByText('Gated content')).not.toBeInTheDocument()
  })

  it('renders an error state when capabilities fail to load', async () => {
    server.use(apiErrorHandler('get', '/api/v1/instance/capabilities', 500, 'boom'))
    renderGate()

    expect(await screen.findByText('Unable to load edition features')).toBeInTheDocument()
    expect(screen.queryByText('Gated content')).not.toBeInTheDocument()
  })
})
