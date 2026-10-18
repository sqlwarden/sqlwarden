import { useQuery } from '@tanstack/react-query'
import { engineDetailQueryOptions } from '#/lib/api/queries/database'
import { backendEngineId } from './engines/registry'

export function useEngineNavigatorOptions(driver: string, enabled: boolean) {
  const { data } = useQuery({
    ...engineDetailQueryOptions(backendEngineId(driver)),
    enabled: enabled && driver !== '',
  })
  return {
    systemObjectsSupported: data?.supports_system_objects ?? false,
    showAllDatabasesSupported: data?.show_all_databases ?? false,
  }
}
