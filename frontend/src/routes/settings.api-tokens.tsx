import { createFileRoute } from '@tanstack/react-router'
import { RoutePending } from '#/components/RoutePending'
import { usePageTitle } from '#/lib/page-title'
import { EmptyState } from '#/components/EmptyState'

export const Route = createFileRoute('/settings/api-tokens')({
  component: SettingsApiTokensPage,
  pendingComponent: RoutePending,
})

function SettingsApiTokensPage() {
  usePageTitle('Personal access tokens', 'Settings')
  return (
    <EmptyState
      icon="key-01"
      message="Personal access tokens"
      description="Personal access tokens aren't available yet. Coming soon."
    />
  )
}
