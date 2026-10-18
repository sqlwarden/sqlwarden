import type { ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { EmptyState } from '#/components/EmptyState'
import { RoutePending } from '#/components/RoutePending'
import { editionCapabilitiesQueryOptions } from '#/lib/api/query'
import { EditionUpsell } from './EditionUpsell'
import { resolveEditionFeature } from './resolve'

interface EditionGateProps {
  feature: string
  children: ReactNode
}

export function EditionGate({ feature, children }: EditionGateProps) {
  const capabilities = useQuery(editionCapabilitiesQueryOptions())

  if (capabilities.isError) return <EmptyState message="Unable to load edition features" />
  if (!capabilities.data) return <RoutePending />

  const access = resolveEditionFeature(capabilities.data, feature)
  if (access.kind === 'available') return <>{children}</>
  if (access.kind === 'locked') return <EditionUpsell feature={access.feature} />
  return null
}
