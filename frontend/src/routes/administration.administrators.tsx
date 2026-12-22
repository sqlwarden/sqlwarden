import { errorMessage } from '#/lib/api/errors'
import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Icon } from '#/lib/icons'
import { createFileRoute } from '@tanstack/react-router'
import { toast } from 'sonner'
import { useListPageState } from '#/hooks/use-list-page-state'
import { isApiError } from '#/lib/api/errors'
import {
  instanceAdminsQueryOptions,
  queryKeys,
  addInstanceAdmin,
  removeInstanceAdmin,
} from '#/lib/api/query'
import { Button } from '#/components/ui/button'
import { Card, CardContent } from '#/components/ui/card'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '#/components/ui/dialog'
import { FormField } from '#/components/ui/field'
import { Input } from '#/components/ui/input'
import { UserAvatar } from '#/components/UserAvatar'
import { SearchInput } from '#/components/SearchInput'
import { TableColumnHeader } from '#/components/TableColumnHeader'
import { TableEmptyState } from '#/components/EmptyState'
import { PaginationFooter } from '#/components/PaginationFooter'
import { RoutePending } from '#/components/RoutePending'
import { Skeleton } from '#/components/ui/skeleton'
import { usePageTitle } from '#/lib/page-title'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '#/components/ui/table'

export const Route = createFileRoute('/administration/administrators')({
  component: SettingsAdministratorsPage,
  pendingComponent: RoutePending,
})

function SettingsAdministratorsPage() {
  usePageTitle('Instance administrators', 'Administration')
  const queryClient = useQueryClient()
  const [isCreating, setIsCreating] = useState(false)
  const [email, setEmail] = useState('')
  const [fieldError, setFieldError] = useState<string | null>(null)
  const { query, searchText, setSearchText, clearSearch, setPage, setPageSize, toggleSort } =
    useListPageState({
      page: 1,
      page_size: 10,
      sort: 'created_at',
      order: 'asc',
      q: '',
    })

  const administrators = useQuery(instanceAdminsQueryOptions(query))
  const data = administrators.data
  const items = data?.items ?? []
  const page = data?.page ?? Number(query.page ?? 1)
  const pageSize = data?.page_size ?? Number(query.page_size ?? 10)
  const total = data?.total ?? 0
  const pageCount = total > 0 ? Math.ceil(total / pageSize) : 1

  const addAdministrator = useMutation({
    mutationFn: async (value: string) => addInstanceAdmin(value),
    onSuccess: async () => {
      setIsCreating(false)
      setEmail('')
      setFieldError(null)
      toast.success('Instance administrator added')
      await queryClient.invalidateQueries({ queryKey: queryKeys.instanceAdminsScope() })
    },
    onError: (error) => {
      if (isApiError(error) && error.fieldErrors?.email) {
        setFieldError(error.fieldErrors.email)
        return
      }

      toast.error(errorMessage(error, 'Failed to add instance administrator'))
    },
  })

  const removeAdministrator = useMutation({
    mutationFn: async (accountId: number) => removeInstanceAdmin(accountId),
    onSuccess: async () => {
      toast.success('Instance administrator removed')
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.instanceAdminsScope() }),
        queryClient.invalidateQueries({ queryKey: queryKeys.session() }),
      ])
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to remove instance administrator'))
    },
  })

  useEffect(() => {
    if (!administrators.error) {
      return
    }

    toast.error(errorMessage(administrators.error, 'Failed to load instance administrators'))
  }, [administrators.error])

  function submitCreate(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const value = email.trim()

    if (!value) {
      setFieldError('Email is required.')
      return
    }

    setFieldError(null)
    void addAdministrator.mutateAsync(value).catch(() => {})
  }

  return (
    <div className="flex flex-col gap-8">
      <div className="flex flex-col gap-3">
        <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div className="flex flex-col gap-1.5">
            <h2 className="font-heading text-2xl font-semibold tracking-tight">
              Instance administrators
            </h2>
            <p className="text-sm text-muted-foreground">
              {!administrators.isLoading && total > 0
                ? `${total} instance administrator${total !== 1 ? 's' : ''}`
                : 'Accounts with full instance access.'}
            </p>
          </div>
          <Dialog
            open={isCreating}
            onOpenChange={(open) => {
              setIsCreating(open)
              if (!open) {
                setEmail('')
                setFieldError(null)
              }
            }}
          >
            <DialogTrigger render={<Button />}>
              <Icon name="plus-sign" size={20} data-icon="inline-start" />
              Add
            </DialogTrigger>
            <DialogContent>
              <DialogHeader>
                <DialogTitle>Add instance administrator</DialogTitle>
                <DialogDescription>
                  Grant instance administrator access to an existing account by email.
                </DialogDescription>
              </DialogHeader>
              <form className="mt-6 flex flex-col gap-4" onSubmit={submitCreate}>
                <FormField label="Email" htmlFor="admin-email" error={fieldError ?? undefined}>
                  <Input
                    id="admin-email"
                    type="email"
                    value={email}
                    onChange={(event) => {
                      setEmail(event.target.value)
                      setFieldError(null)
                    }}
                    placeholder="admin@example.com"
                    aria-invalid={fieldError ? true : undefined}
                    disabled={addAdministrator.isPending}
                  />
                </FormField>

                <DialogFooter>
                  <DialogClose
                    render={
                      <Button type="button" variant="ghost" disabled={addAdministrator.isPending} />
                    }
                  >
                    Cancel
                  </DialogClose>
                  <Button type="submit" disabled={addAdministrator.isPending}>
                    {addAdministrator.isPending ? 'Adding…' : 'Add'}
                  </Button>
                </DialogFooter>
              </form>
            </DialogContent>
          </Dialog>
        </div>

        <SearchInput
          value={searchText}
          onValueChange={setSearchText}
          onClear={clearSearch}
          placeholder="Search instance administrators"
        />
      </div>

      <Card>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>
                  <TableColumnHeader label="Account" />
                </TableHead>
                <TableHead>
                  <TableColumnHeader
                    label="Account ID"
                    sort="account_id"
                    currentSort={query.sort}
                    currentOrder={query.order}
                    onSortChange={toggleSort}
                  />
                </TableHead>
                <TableHead>
                  <TableColumnHeader
                    label="Added"
                    sort="created_at"
                    currentSort={query.sort}
                    currentOrder={query.order}
                    onSortChange={toggleSort}
                  />
                </TableHead>
                <TableHead className="w-1 text-right">
                  <TableColumnHeader label="Actions" />
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {administrators.isLoading ? <AdministratorsTableSkeleton /> : null}
              {administrators.isError ? (
                <TableEmptyState
                  colSpan={4}
                  compact
                  message="Failed to load instance administrators."
                />
              ) : null}
              {!administrators.isLoading && !administrators.isError && items.length === 0 ? (
                <TableEmptyState
                  colSpan={4}
                  compact
                  message={
                    query.q
                      ? 'No instance administrators matched your search.'
                      : 'No instance administrators exist yet.'
                  }
                />
              ) : null}
              {items.map((administrator) => (
                <TableRow key={administrator.account_id}>
                  <TableCell>
                    <div className="flex min-w-0 items-center gap-3">
                      <UserAvatar
                        value={administrator.account?.name || administrator.account?.email || 'A'}
                      />
                      <div className="min-w-0">
                        <div className="truncate font-medium text-foreground">
                          {administrator.account?.name ?? 'Unknown'}
                        </div>
                        <div className="truncate text-muted-foreground">
                          {administrator.account?.email ?? 'Unknown'}
                        </div>
                      </div>
                    </div>
                  </TableCell>
                  <TableCell className="text-muted-foreground">
                    {administrator.account_id}
                  </TableCell>
                  <TableCell className="text-muted-foreground">
                    {new Intl.DateTimeFormat(undefined, {
                      year: 'numeric',
                      month: 'short',
                      day: 'numeric',
                    }).format(new Date(administrator.created_at))}
                  </TableCell>
                  <TableCell className="text-right">
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="cursor-pointer text-destructive hover:text-destructive"
                      disabled={removeAdministrator.isPending}
                      onClick={() => {
                        void removeAdministrator
                          .mutateAsync(administrator.account_id)
                          .catch(() => {})
                      }}
                    >
                      <Icon name="delete-02" size={20} data-icon="inline-start" />
                      Remove
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      {!administrators.isLoading && !administrators.isError && items.length > 0 ? (
        <PaginationFooter
          itemLabel="instance administrators"
          page={page}
          pageCount={pageCount}
          pageSize={pageSize}
          total={total}
          isFetching={administrators.isFetching}
          onPageChange={setPage}
          onPageSizeChange={setPageSize}
        />
      ) : null}
    </div>
  )
}

function AdministratorsTableSkeleton() {
  return (
    <>
      {Array.from({ length: 5 }).map((_, index) => (
        <TableRow key={index}>
          <TableCell>
            <div className="flex items-center gap-3">
              <Skeleton className="size-8 rounded-full" />
              <div className="flex flex-col gap-2">
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-3 w-40" />
              </div>
            </div>
          </TableCell>
          <TableCell>
            <Skeleton className="h-4 w-24" />
          </TableCell>
          <TableCell>
            <Skeleton className="h-4 w-24" />
          </TableCell>
          <TableCell className="text-right">
            <Skeleton className="ml-auto h-8 w-8 rounded-md" />
          </TableCell>
        </TableRow>
      ))}
    </>
  )
}
