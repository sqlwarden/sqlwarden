import { useEffect } from 'react'
import { useQuery } from '@tanstack/react-query'
import {
  allOrgWorkspaceConnectionsQueryOptions,
  workspaceSessionsQueryOptions,
} from '#/lib/api/query'
import type { Workspace } from '#/lib/api/types'
import { useSession } from '#/hooks/use-session'
import { useIde } from './useIdeStore'

/**
 * Keeps the persisted database sessions map honest for one workspace. The map
 * survives page reloads, so a returning user would otherwise see "connected" dots and
 * stale ids of database sessions that expired while they were away.
 * Polls the authoritative backend list (and refetches on window focus) and
 * reconciles it into the store, scoped to this workspace's connections so
 * other workspaces' sessions are left alone. Holders of policy:read receive
 * every account's sessions, so only the signed-in account's rows are adopted.
 */
export function useSessionSync(orgSlug: string, workspace: Workspace) {
  const syncSessions = useIde((s) => s.syncSessions)

  const connections = useQuery(allOrgWorkspaceConnectionsQueryOptions(orgSlug, workspace.id))

  const sessionsQuery = useQuery(workspaceSessionsQueryOptions(orgSlug, workspace.id))

  const accountId = useSession().data?.account.id

  useEffect(() => {
    if (!sessionsQuery.data || !connections.data || accountId === undefined) return
    const map: Record<number, string> = {}
    for (const s of sessionsQuery.data.items) {
      if (s.account_id !== accountId) continue
      map[s.connection_id] = s.session_id
    }
    syncSessions(
      map,
      connections.data.items.map((c) => c.id),
    )
  }, [sessionsQuery.data, connections.data, accountId, syncSessions])
}
