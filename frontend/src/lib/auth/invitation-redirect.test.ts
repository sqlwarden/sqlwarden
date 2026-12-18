import { describe, expect, it } from 'vitest'
import { acceptedInvitationDestination } from './invitation-redirect'

const organization = { id: 4, slug: 'acme', name: 'Acme', created_at: '', updated_at: '' }

describe('acceptedInvitationDestination', () => {
  it('opens the organization for the invited account', () => {
    expect(acceptedInvitationDestination({ organization, authenticated_as_invitee: true })).toBe(
      '/orgs/acme',
    )
  })

  it('sends signed-out and other accounts to login with the organization as destination', () => {
    expect(acceptedInvitationDestination({ organization, authenticated_as_invitee: false })).toBe(
      '/login?redirect=%2Forgs%2Facme',
    )
  })
})
