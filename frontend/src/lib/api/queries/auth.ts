import { keepPreviousData, queryOptions } from '@tanstack/react-query'
import { api } from '#/lib/api/client'
import type {
  Account,
  AccessTokenResponse,
  AcceptOrganizationInvitationResponse,
  AccountOrganization,
  ListQuery,
  OrganizationInvitationDetails,
  Paginated,
  SessionResponse,
  SetupResponse,
  SetupStatusResponse,
} from '#/lib/api/types'
import { queryKeys } from '#/lib/api/query-keys'
import type { SetupFormValues } from '#/lib/setup/setup-payload'

export function setupStatusQueryOptions() {
  return queryOptions({
    queryKey: queryKeys.setupStatus(),
    queryFn: () => api.get<SetupStatusResponse>('/api/setup/status', { skipAuth: true }),
    staleTime: 60_000,
  })
}

export function sessionQueryOptions() {
  return queryOptions({
    queryKey: queryKeys.session(),
    queryFn: () => api.get<SessionResponse>('/api/v1/session'),
    staleTime: 60_000,
  })
}

export function accountOrganizationsQueryOptions(query?: ListQuery) {
  return queryOptions({
    queryKey: queryKeys.accountOrganizations(query),
    queryFn: () => api.get<Paginated<AccountOrganization>>('/api/v1/account/orgs', { query }),
    placeholderData: keepPreviousData,
  })
}

export function invitationQueryOptions(token: string) {
  return queryOptions({
    queryKey: queryKeys.invitation(token),
    queryFn: () => api.get<OrganizationInvitationDetails>(`/api/v1/invitations/${token}`),
    retry: false,
  })
}

export function acceptInvitation(token: string, body: { name: string; password: string }) {
  return api.post<AcceptOrganizationInvitationResponse>(`/api/v1/invitations/${token}/accept`, body)
}

export function loginWithPassword(credentials: { email: string; password: string }) {
  return api.post<AccessTokenResponse>('/api/v1/auth/login', credentials, { skipAuth: true })
}

export function logoutSession() {
  return api.post<void>('/api/v1/auth/logout')
}

export function completeSetup(payload: SetupFormValues | Record<string, never>) {
  return api.post<SetupResponse>('/api/setup', payload, { skipAuth: true })
}

export function updateAccountProfile(body: { name: string }) {
  return api.patch<Account>('/api/v1/account', body)
}

export function updateAccountPassword(body: { current_password: string; new_password: string }) {
  return api.patch<void>('/api/v1/account/password', body)
}
