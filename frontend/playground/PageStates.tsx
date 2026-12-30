import { EmptyState } from '#/components/EmptyState'
import { Button } from '#/components/ui/button'
import { Skeleton } from '#/components/ui/skeleton'

export function ListLoading({ label }: { label: string }) {
  return (
    <div role="status" aria-label={'Loading ' + label} className="mt-6 divide-y rounded-xl border">
      {Array.from({ length: 4 }, (_, i) => (
        <div key={i} className="flex items-center gap-3 p-4">
          <Skeleton className="size-8 rounded-md" />
          <div className="grid gap-2">
            <Skeleton className="h-3.5 w-36" />
            <Skeleton className="h-3 w-52" />
          </div>
        </div>
      ))}
    </div>
  )
}

export function ListError({ message }: { message: string }) {
  return (
    <EmptyState
      icon="alert-triangle"
      message={message}
      description="Check your network, then try again."
      action={
        <Button variant="outline" size="lg">
          Try again
        </Button>
      }
    />
  )
}
