import { Badge } from '#/components/ui/badge'
import { Tip } from './schema-diagram/Tip'

export function ConnectionNeedsReentryBadge() {
  return (
    <Tip label="This connection was saved in an older format. Edit it and enter its settings again to connect.">
      <Badge variant="outline" className="border-warning/40 bg-warning/10 text-warning">
        Needs re-entry
      </Badge>
    </Tip>
  )
}
