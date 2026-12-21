import { describe, expect, it } from 'vitest'
import { acceptedInvitationDestination } from './invitation-redirect'

const organization = { id: 4, slug: 'acme', name: 'Acme', created_at: '', updated_at: '' }

describe('acceptedInvitationDestination', () => {
  it('opens the organization for the invited account', () => {
    expect(
      acceptedInvitationDestination(
        { organization, authenticated_as_invitee: true },
        { token: 'abc', signedIn: true },
      ),
    ).toBe('/orgs/acme')
  })

  it('sends a signed-out visitor to login and back to the invitation', () => {
    expect(
      acceptedInvitationDestination(
        { organization, authenticated_as_invitee: false },
        { token: 'abc', signedIn: false },
      ),
    ).toBe('/login?redirect=%2Finvitations%2Fabc')
  })

  it('keeps a different signed-in account on the invitation', () => {
    expect(
      acceptedInvitationDestination(
        { organization, authenticated_as_invitee: false },
        { token: 'abc', signedIn: true },
      ),
    ).toBeNull()
  })
})
