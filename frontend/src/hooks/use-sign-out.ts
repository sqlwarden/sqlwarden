import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { logoutSession } from '#/lib/api/query'
import { clearAccessToken } from '#/lib/auth/access-token'
import { clearAuthScopedQueryCache } from '#/lib/auth/query-cache'

/**
 * Signs the current account out. Local credentials and cached account data are
 * dropped even when the server request fails, so a user can always end the
 * sign-in session in this browser.
 */
export function useSignOut() {
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  const { mutate, isPending } = useMutation({
    mutationFn: logoutSession,
    onSettled: async () => {
      clearAccessToken()
      clearAuthScopedQueryCache(queryClient)
      await navigate({ to: '/login', replace: true })
    },
  })

  return { signOut: () => mutate(), isPending }
}
