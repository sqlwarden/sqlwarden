import { keepPreviousData, queryOptions } from '@tanstack/react-query'
import { api } from '#/lib/api/client'
import type {
  Account,
  InstanceAdmin,
  InstanceConfiguration,
  EditionCapabilities,
  InstanceSettings,
  InstanceSettingsPatch,
  ListQuery,
  Organization,
  Paginated,
} from '#/lib/api/types'
import { queryKeys } from '#/lib/api/query-keys'

export function instanceOrganizationsQueryOptions(query?: ListQuery) {
  return queryOptions({
    queryKey: queryKeys.instanceOrganizations(query),
    queryFn: () => api.get<Paginated<Organization>>('/api/v1/instance/orgs', { query }),
    placeholderData: keepPreviousData,
  })
}

export function instanceAccountsQueryOptions(query?: ListQuery) {
  return queryOptions({
    queryKey: queryKeys.instanceAccounts(query),
    queryFn: () => api.get<Paginated<Account>>('/api/v1/instance/accounts', { query }),
    placeholderData: keepPreviousData,
  })
}

export function instanceAdminsQueryOptions(query?: ListQuery) {
  return queryOptions({
    queryKey: queryKeys.instanceAdmins(query),
    queryFn: () => api.get<Paginated<InstanceAdmin>>('/api/v1/instance/admins', { query }),
    placeholderData: keepPreviousData,
  })
}

export function instanceSettingsQueryOptions() {
  return queryOptions({
    queryKey: queryKeys.instanceSettings(),
    queryFn: () => api.get<InstanceSettings>('/api/v1/instance/settings'),
    staleTime: 60_000,
  })
}

export function instanceConfigurationQueryOptions() {
  return queryOptions({
    queryKey: queryKeys.instanceConfiguration(),
    queryFn: () => api.get<InstanceConfiguration>('/api/v1/instance/configuration'),
    staleTime: 60_000,
  })
}

export function editionCapabilitiesQueryOptions() {
  return queryOptions({
    queryKey: queryKeys.editionCapabilities(),
    queryFn: () => api.get<EditionCapabilities>('/api/v1/instance/capabilities'),
    staleTime: 60_000,
  })
}

export function createInstanceOrganization(body: { name: string; slug: string }) {
  return api.post<Organization>('/api/v1/orgs', body)
}

export function createInstanceAccount(body: { name: string; email: string; password: string }) {
  return api.post<Account>('/api/v1/instance/accounts', body)
}

export function addInstanceAdmin(email: string) {
  return api.post<void>('/api/v1/instance/admins', { email })
}

export function removeInstanceAdmin(accountId: string | number) {
  return api.delete<void>(`/api/v1/instance/admins/${accountId}`)
}

export function updateInstanceSettings(patch: InstanceSettingsPatch) {
  return api.patch<InstanceSettings>('/api/v1/instance/settings', patch)
}
