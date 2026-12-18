import type { OrganizationInvitationDetails } from '#/lib/api/types'

/**
 * Where to send someone who opens an already accepted invitation: into the
 * organization when signed in as the invitee, otherwise to login with the
 * organization as the post-login destination.
 */
export function acceptedInvitationDestination(
  details: Pick<OrganizationInvitationDetails, 'organization' | 'authenticated_as_invitee'>,
): string {
  const target = `/orgs/${details.organization.slug}`
  return details.authenticated_as_invitee ? target : `/login?redirect=${encodeURIComponent(target)}`
}
