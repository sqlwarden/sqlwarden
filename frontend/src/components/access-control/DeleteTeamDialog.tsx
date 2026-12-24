import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { RemovalDialog } from '#/components/access-control/RemovalDialog'
import { errorMessage } from '#/lib/api/errors'
import { refreshOrganizationAccess } from '#/lib/api/organization-cache'
import { deleteOrgTeam, queryKeys } from '#/lib/api/query'
import type { Team } from '#/lib/api/types'
import { usePageTitleScope } from '#/lib/page-title'
import { toastAccessChange } from '#/lib/toast-access-change'

export function DeleteTeamDialog({ orgSlug, team }: { orgSlug: string; team: Team }) {
  const organizationName = usePageTitleScope().organizationName ?? orgSlug
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  const deleteTeam = useMutation({
    mutationFn: async () => deleteOrgTeam(orgSlug, team.slug),
    onSuccess: async (removal) => {
      toastAccessChange('Team deleted', removal)
      // Leave first: this page would load the deleted team again and get a 404.
      await navigate({ to: '/orgs/$org_slug/teams', params: { org_slug: orgSlug }, replace: true })
      queryClient.removeQueries({ queryKey: queryKeys.orgTeam(orgSlug, team.slug) })
      queryClient.removeQueries({ queryKey: queryKeys.orgTeamMembersScope(orgSlug, team.slug) })
      await refreshOrganizationAccess(queryClient, orgSlug)
    },
  })

  return (
    <RemovalDialog
      action="Delete team"
      pendingAction="Deleting..."
      title={`Delete the team ${team.name}?`}
      isPending={deleteTeam.isPending}
      error={
        deleteTeam.error
          ? errorMessage(deleteTeam.error, 'Unable to delete the team. Try again.')
          : undefined
      }
      onConfirm={() => deleteTeam.mutate()}
      onOpen={() => deleteTeam.reset()}
    >
      <p>
        The team and its role assignments are deleted, and it is removed from every workspace. You
        cannot undo this.
      </p>
      <ul>
        <li>
          Team members stay in {organizationName}, but lose the access they have only through this
          team.
        </li>
        <li>
          Open database sessions of all team members in this organization are closed, and
          uncommitted changes are rolled back.
        </li>
      </ul>
    </RemovalDialog>
  )
}
