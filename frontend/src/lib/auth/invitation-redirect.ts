import type { OrganizationInvitationDetails } from '#/lib/api/types'

/**
 * Where to send someone who opens an already accepted invitation. The invitee
 * goes into the organization. A signed-out visitor signs in and returns to the
 * invitation, which then re-evaluates who they are. A different signed-in
 * account stays on the invitation (null) so it can explain the mismatch
 * instead of landing on an organization it cannot open.
 */
export function acceptedInvitationDestination(
  details: Pick<OrganizationInvitationDetails, 'organization' | 'authenticated_as_invitee'>,
  { token, signedIn }: { token: string; signedIn: boolean },
): string | null {
  if (details.authenticated_as_invitee) return `/orgs/${details.organization.slug}`
  if (signedIn) return null
  return `/login?redirect=${encodeURIComponent(`/invitations/${token}`)}`
}
