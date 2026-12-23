import type { QueryClient } from '@tanstack/react-query'

// Account-scoped data includes effective permissions, org membership, roles, and
// instance administrator state. It must not survive logout/login account switches.
export function clearAuthScopedQueryCache(queryClient: QueryClient) {
  queryClient.clear()
}
