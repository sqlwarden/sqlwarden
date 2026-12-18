import { useEffect } from 'react'
import { useQuery } from '@tanstack/react-query'
import {
  allOrgWorkspaceConnectionsQueryOptions,
  workspaceSessionsQueryOptions,
} from '#/lib/api/query'
import type { Workspace } from '#/lib/api/types'
import { useIde } from './useIdeStore'

/**
 * Keeps the persisted sessions map honest for one workspace. The map survives
 * page reloads, so a returning user would otherwise see "connected" dots and
 * stale session ids for server sessions that expired while they were away.
 * Polls the authoritative backend list (and refetches on window focus) and
 * reconciles it into the store, scoped to this workspace's connections so
 * other workspaces' sessions are left alone.
 */
export function useSessionSync(orgSlug: string, workspace: Workspace) {
  const syncSessions = useIde((s) => s.syncSessions)

  const connections = useQuery(allOrgWorkspaceConnectionsQueryOptions(orgSlug, workspace.id))

  const sessionsQuery = useQuery(workspaceSessionsQueryOptions(orgSlug, workspace.id))

  useEffect(() => {
    if (!sessionsQuery.data || !connections.data) return
    const map: Record<number, string> = {}
    for (const s of sessionsQuery.data.items) {
      map[s.connection_id] = s.session_id
    }
    syncSessions(
      map,
      connections.data.items.map((c) => c.id),
    )
  }, [sessionsQuery.data, connections.data, syncSessions])
}
