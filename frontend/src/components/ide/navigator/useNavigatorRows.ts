import { useEffect, useState } from 'react'
import { partialMatchKey, useQueries, useQueryClient } from '@tanstack/react-query'
import { isSessionRequired } from '#/lib/api/errors'
import { isListingErrorOutdated, schemaNodesQueryOptions } from '#/lib/api/query'
import { queryKeys } from '#/lib/api/query-keys'
import type { NavigatorListing, NavigatorTree, ScopePath } from '#/lib/api/types'
import { isSessionGone, useEvictGoneSession } from '../sessionErrors'
import { useIde } from '../useIdeStore'
import { flattenNavigator, type ListingState } from './model'

interface NavigatorRowsInput {
  orgSlug: string
  workspaceId: number
  connectionId: number
  sessionId?: string
  tree: NavigatorTree | undefined
  filter: string
}

/**
 * Flattens the navigator from the node-listing query cache and keeps a query
 * observer on every expanded folder. Collapsed folders are read from the cache
 * only (for filtering), so the hook also re-renders on any node-cache write.
 */
export function useNavigatorRows({
  orgSlug,
  workspaceId,
  connectionId,
  sessionId,
  tree,
  filter,
}: NavigatorRowsInput) {
  const queryClient = useQueryClient()
  const expandedNodes = useIde((s) => s.expandedNodes)
  const setNodeExpanded = useIde((s) => s.setNodeExpanded)
  const prefix = `nav:${connectionId}:`
  useNodeCacheSubscription(orgSlug, workspaceId, connectionId)

  const listing = (parent: ScopePath, folder: string): ListingState | undefined => {
    const state = queryClient.getQueryState<NavigatorListing>(
      queryKeys.connectionSchemaNodes(orgSlug, workspaceId, connectionId, parent, folder),
    )
    if (!state) return undefined
    if (state.data) return { status: 'ready', listing: state.data }
    if (state.status === 'error') {
      return isSessionRequired(state.error) || isSessionGone(state.error)
        ? { status: 'session_required' }
        : { status: 'error' }
    }
    return { status: 'loading' }
  }

  const { rows, requests } = tree
    ? flattenNavigator({
        tree,
        isExpanded: (key, defaultOpen) => expandedNodes[prefix + key] ?? defaultOpen,
        listing,
        filter,
      })
    : { rows: [], requests: [] }

  const results = useQueries({
    queries: requests.map((request) =>
      schemaNodesQueryOptions(
        orgSlug,
        workspaceId,
        connectionId,
        request.parent,
        request.folder,
        sessionId,
      ),
    ),
  })
  // An answer about an earlier session must not end the one opened since.
  useEvictGoneSession(
    connectionId,
    results.map((result) =>
      sessionId && isListingErrorOutdated(result.error, sessionId) ? null : result.error,
    ),
  )
  // Must stay below useQueries: its effect hands the new session to the
  // observers, and a refetch before that would repeat the old request.
  useEffect(() => {
    if (!sessionId) return
    for (const result of results) {
      if (result.isLoadingError && isListingErrorOutdated(result.error, sessionId)) {
        void result.refetch({ cancelRefetch: false })
      }
    }
  }, [results, sessionId])

  return {
    rows,
    toggle: (key: string, expanded: boolean) => setNodeExpanded(prefix + key, expanded),
    retry: (parent: ScopePath, folder: string) =>
      queryClient.resetQueries({
        queryKey: queryKeys.connectionSchemaNodes(
          orgSlug,
          workspaceId,
          connectionId,
          parent,
          folder,
        ),
      }),
  }
}

function useNodeCacheSubscription(orgSlug: string, workspaceId: number, connectionId: number) {
  const queryClient = useQueryClient()
  const [, setVersion] = useState(0)
  useEffect(() => {
    const scope = queryKeys.connectionSchemaNodesScope(orgSlug, workspaceId, connectionId)
    return queryClient.getQueryCache().subscribe((event) => {
      if (event.type !== 'updated' && event.type !== 'removed') return
      if (partialMatchKey(event.query.queryKey, scope)) setVersion((v) => v + 1)
    })
  }, [queryClient, orgSlug, workspaceId, connectionId])
}
