import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { RemovalDialog } from '#/components/access-control/RemovalDialog'
import { useSession } from '#/hooks/use-session'
import { errorMessage } from '#/lib/api/errors'
import {
  dropOrganizationFromSession,
  forgetOrganization,
  refreshOrganizationAccess,
} from '#/lib/api/organization-cache'
import { queryKeys, removeOrgMember } from '#/lib/api/query'
import type { OrgMember } from '#/lib/api/types'
import { usePageTitleScope } from '#/lib/page-title'
import { toastAccessChange } from '#/lib/toast-access-change'

/** Removes a member from the organization. For the signed-in account it is the way to leave. */
export function RemoveMemberDialog({ orgSlug, member }: { orgSlug: string; member: OrgMember }) {
  const session = useSession()
  const isSelf = session.data?.account.id === member.account_id
  const name = member.name || member.email
  const organizationName = usePageTitleScope().organizationName ?? orgSlug
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  // Both leave the page before its data is dropped or reloaded: the page would
  // load the removed member again and get a 404.
  async function leaveOrganization() {
    dropOrganizationFromSession(queryClient, orgSlug)
    await navigate({ to: '/', replace: true })
    forgetOrganization(queryClient, orgSlug)
    await queryClient.invalidateQueries({ queryKey: queryKeys.session() })
  }

  async function returnToMembers() {
    await navigate({ to: '/orgs/$org_slug/users', params: { org_slug: orgSlug }, replace: true })
    queryClient.removeQueries({ queryKey: queryKeys.orgMember(orgSlug, member.account_id) })
    await refreshOrganizationAccess(queryClient, orgSlug)
  }

  const removeMember = useMutation({
    mutationFn: async () => removeOrgMember(orgSlug, member.account_id),
    onSuccess: async (removal) => {
      toastAccessChange(isSelf ? `You left ${organizationName}` : 'Member removed', removal)
      await (isSelf ? leaveOrganization() : returnToMembers())
    },
  })

  const dialog = {
    isPending: removeMember.isPending,
    error: removeMember.error
      ? errorMessage(removeMember.error, 'Unable to remove the member. Try again.')
      : undefined,
    onConfirm: () => removeMember.mutate(),
    onOpen: () => removeMember.reset(),
  }

  if (isSelf) {
    return (
      <RemovalDialog
        {...dialog}
        action="Leave organization"
        pendingAction="Leaving..."
        title={`Leave ${organizationName}?`}
      >
        <p>
          You lose access to {organizationName}. You can return only if someone invites you again.
        </p>
        <ul>
          <li>
            Your role assignments, team memberships, and workspace memberships in this organization
            are removed. A new invitation does not bring them back.
          </li>
          <li>Your open database sessions are closed, and uncommitted changes are rolled back.</li>
          <li>
            Your private files are kept, but nobody can open them unless you are added to their
            workspace again.
          </li>
        </ul>
        <p>Your account is not deleted.</p>
      </RemovalDialog>
    )
  }

  return (
    <RemovalDialog
      {...dialog}
      action="Remove from organization"
      pendingAction="Removing..."
      title={`Remove ${name} from ${organizationName}?`}
    >
      <p>
        {name} loses access to {organizationName}.
      </p>
      <ul>
        <li>
          Role assignments, team memberships, and workspace memberships in this organization are
          removed. A new invitation does not bring them back.
        </li>
        <li>Open database sessions are closed, and uncommitted changes are rolled back.</li>
        <li>
          Private files are kept, but nobody can open them unless {name} is added to their workspace
          again.
        </li>
      </ul>
      <p>{name}&apos;s account is not deleted.</p>
    </RemovalDialog>
  )
}
