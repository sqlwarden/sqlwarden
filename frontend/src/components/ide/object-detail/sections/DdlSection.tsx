import { useQuery } from '@tanstack/react-query'
import { orgConnectionObjectDefinitionQueryOptions } from '#/lib/api/queries/database'
import { sourceDescriptor } from '../baseRenderer'
import { SourcePane } from '../ReadOnlySqlView'
import type { ObjectViewModel } from '../registry'

export function DdlSection({ vm }: { vm: ObjectViewModel }) {
  // Engines leave most definitions out of bulk object inspection for cost
  // reasons. Without an inline descriptor, fetch the definition only when this
  // section is actually opened.
  const inline = sourceDescriptor(vm.detail, 'DDL') ?? sourceDescriptor(vm.detail, 'Definition')

  const lazy = useQuery(
    orgConnectionObjectDefinitionQueryOptions(
      vm.orgSlug,
      vm.workspaceId,
      vm.connectionId,
      vm.sessionId || undefined,
      vm.detail.ref,
      inline === null,
    ),
  )

  const body = inline ?? lazy.data?.source?.body ?? null

  if (body === null) {
    if (inline === null && lazy.isLoading) {
      return <div className="p-4 text-xs text-muted-foreground">Loading definition…</div>
    }
    if (inline === null && lazy.isError) {
      return <div className="p-4 text-xs text-muted-foreground">Could not load definition.</div>
    }
    return <div className="p-4 text-xs text-muted-foreground">No definition available.</div>
  }
  return <SourcePane value={body} />
}
