import type { Connection } from '#/lib/api/types'
import { Alert, AlertDescription, AlertTitle } from '#/components/ui/alert'
import { Button } from '#/components/ui/button'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '#/components/ui/dialog'
import { Input } from '#/components/ui/input'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '#/components/ui/tabs'
import { driverBrands } from './connection-drivers/index'
import { TestStatusIndicator } from './ConnectionTestStatus'
import { ConnectionSshFields } from './ConnectionSshFields'
import { ConnectionTlsFields } from './ConnectionTlsFields'
import { DriverBadge } from './DriverBadge'
import {
  DriverFields,
  FormField,
  ShowAllDatabasesField,
  ShowSystemSchemasField,
} from './ConnectionFormFields'
import { useEditConnectionForm } from './useEditConnectionForm'

type Props = {
  open: boolean
  onOpenChange: (open: boolean) => void
  orgSlug: string
  workspaceId: number
  connection: Connection | undefined
}

export function EditConnectionDialog({
  open,
  onOpenChange,
  orgSlug,
  workspaceId,
  connection,
}: Props) {
  const form = useEditConnectionForm({
    open,
    onOpenChange,
    orgSlug,
    workspaceId,
    connection,
  })

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    form.submit()
  }
  const isPending = form.updateConnection.isPending || form.reload.isPending
  const fieldsDisabled = isPending || form.loading

  return (
    <Dialog open={open} onOpenChange={form.handleOpenChange}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Edit Connection</DialogTitle>
        </DialogHeader>

        <form onSubmit={handleSubmit} className="flex flex-col">
          <div className="flex max-h-[min(680px,calc(100svh-10rem))] flex-col gap-4 overflow-y-auto px-1 pb-1 -mx-1">
            {connection?.needs_reentry ? (
              <Alert className="border-warning/40">
                <AlertTitle className="text-warning">
                  Enter this connection's settings again
                </AlertTitle>
                <AlertDescription>
                  It was saved in an older format that could not be upgraded. Fill in the host,
                  credentials, and other settings, then save to use it again.
                </AlertDescription>
              </Alert>
            ) : null}
            <div className="flex items-center gap-3 rounded-lg border border-border bg-muted/40 p-3">
              <DriverBadge driver={form.driver.id} size="md" className="size-8 shrink-0" />
              <div className="min-w-0 flex-1">
                <div className="text-xs font-medium text-foreground">{form.driver.label}</div>
                <div className="truncate text-[10px] text-muted-foreground">
                  {driverBrands[form.driver.id]?.description}
                </div>
              </div>
            </div>

            <Tabs defaultValue="general" className="gap-3">
              <TabsList variant="line">
                <TabsTrigger value="general">General</TabsTrigger>
                {form.tlsSpec ? <TabsTrigger value="tls">TLS / SSL</TabsTrigger> : null}
                {form.sshSupported ? <TabsTrigger value="ssh">SSH tunnel</TabsTrigger> : null}
              </TabsList>

              <TabsContent value="general" className="flex flex-col gap-4">
                <div className="grid grid-cols-6 gap-3">
                  <div className="col-span-6">
                    <FormField label="Name" error={form.errors.name}>
                      <Input
                        value={form.name}
                        disabled={isPending}
                        placeholder={`My ${form.driver.label}`}
                        aria-invalid={form.errors.name ? true : undefined}
                        onChange={(e) => form.changeName(e.target.value)}
                      />
                    </FormField>
                  </div>

                  {form.loadFailed ? (
                    <p className="col-span-6 text-xs text-destructive">
                      Connection details could not be loaded.
                    </p>
                  ) : form.loading ? (
                    <p className="col-span-6 text-xs text-muted-foreground">
                      Loading connection details…
                    </p>
                  ) : (
                    <DriverFields
                      fields={form.resolvedFields}
                      bindSecret={form.bindSecret}
                      values={form.fields}
                      errors={form.errors.fields}
                      disabled={fieldsDisabled}
                      onChange={form.changeField}
                      scopeDiscovery={form.scopeDiscovery}
                      defaultScope={form.defaultScope}
                      onDatabaseChange={form.selectDatabase}
                      onSchemaChange={form.selectSchema}
                    />
                  )}

                  {form.showAllDatabasesSupported ? (
                    <div className="col-span-6">
                      <ShowAllDatabasesField
                        checked={form.showAllDatabases}
                        disabled={fieldsDisabled || form.showAllDatabasesForced}
                        onChange={form.changeShowAllDatabases}
                      />
                    </div>
                  ) : null}

                  {form.systemObjectsSupported ? (
                    <div className="col-span-6">
                      <ShowSystemSchemasField
                        checked={form.showSystemSchemas}
                        disabled={fieldsDisabled}
                        onChange={form.changeShowSystemSchemas}
                      />
                    </div>
                  ) : null}
                </div>
              </TabsContent>

              {form.tlsSpec ? (
                <TabsContent value="tls" className="flex flex-col gap-3">
                  <ConnectionTlsFields
                    spec={form.tlsSpec}
                    value={form.tls}
                    disabled={fieldsDisabled}
                    bindSecret={form.bindSecret}
                    onChange={form.changeTls}
                  />
                </TabsContent>
              ) : null}

              {form.sshSupported ? (
                <TabsContent value="ssh" className="flex flex-col gap-3">
                  <ConnectionSshFields
                    value={form.ssh}
                    disabled={fieldsDisabled}
                    bindSecret={form.bindSecret}
                    onChange={form.changeSsh}
                  />
                </TabsContent>
              ) : null}
            </Tabs>

            {form.errors._form ? (
              <p className="text-xs text-destructive">{form.errors._form}</p>
            ) : null}

            {form.conflict === 'active-sessions' ? (
              <div className="flex flex-col gap-2 rounded-lg border border-destructive/40 bg-destructive/5 p-3">
                <p className="text-xs text-destructive">
                  This connection has active database sessions. Saving these changes will end them.
                </p>
                <Button
                  type="button"
                  variant="destructive"
                  size="sm"
                  className="self-start"
                  disabled={isPending}
                  onClick={() => form.submit(true)}
                >
                  Save anyway
                </Button>
              </div>
            ) : null}

            {form.conflict === 'changed' ? (
              <Alert variant="destructive">
                <AlertTitle>This connection was changed by someone else</AlertTitle>
                <AlertDescription>
                  Your changes were not saved. Reload to see the current settings. This discards the
                  changes you made here.
                </AlertDescription>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="mt-1.5 justify-self-start"
                  disabled={isPending}
                  onClick={() => form.reload.mutate()}
                >
                  {form.reload.isPending ? 'Reloading…' : 'Reload settings'}
                </Button>
              </Alert>
            ) : null}
          </div>

          <DialogFooter className="mt-4 items-center gap-3 border-t border-border/60 pt-4 sm:justify-between">
            <div className="flex min-w-0 items-center gap-3">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={!form.requiredFieldsFilled || form.testConnection.isPending || isPending}
                onClick={() => void form.testConnection.mutateAsync().catch(() => {})}
              >
                {form.testConnection.isPending ? 'Testing…' : 'Test Connection'}
              </Button>
              <TestStatusIndicator state={form.testState} />
            </div>
            <div className="flex items-center gap-2">
              <DialogClose render={<Button type="button" variant="ghost" disabled={isPending} />}>
                Cancel
              </DialogClose>
              <Button type="submit" disabled={isPending || !form.canSubmit}>
                {form.updateConnection.isPending ? 'Saving…' : 'Save'}
              </Button>
            </div>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
