import { errorMessage, isApiError } from '#/lib/api/errors'
import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Navigate, createFileRoute } from '@tanstack/react-router'
import { toast } from 'sonner'
import {
  orgEffectivePermissionsQueryOptions,
  orgRuntimeSettingsQueryOptions,
  queryKeys,
  updateOrgRuntimeSettings,
  clearOrgQueryHistory,
  clearOrgQueryFavorites,
} from '#/lib/api/query'
import {
  buildRuntimeSettingsPatch,
  hasRuntimeSettingsChanges,
  runtimeSettingsFormState,
  type RuntimeSettingsFormState,
} from '#/lib/api/runtime-settings-form'
import type {
  OrganizationRuntimeOverrideValues,
  QueryFavoritesMode,
  QueryHistoryMode,
} from '#/lib/api/types'
import { hasPermission, permission } from '#/lib/permissions'
import {
  bytesInUnit,
  bytesToSize,
  byteUnitOptions,
  formatBytesValue,
  sizeToBytes,
  type ByteUnit,
} from '#/lib/units'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '#/components/ui/card'
import { Input } from '#/components/ui/input'
import { Checkbox } from '#/components/ui/checkbox'
import { Alert, AlertDescription, AlertTitle } from '#/components/ui/alert'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '#/components/ui/alert-dialog'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '#/components/ui/select'
import { RoutePending } from '#/components/RoutePending'
import { OverrideField } from '#/components/settings/OverrideField'
import { UnitInputField } from '#/components/settings/UnitInputField'

export const Route = createFileRoute('/orgs/$org_slug/settings/runtime')({
  component: LegacyRuntimeSettingsRedirect,
})

function LegacyRuntimeSettingsRedirect() {
  const { org_slug: orgSlug } = Route.useParams()
  return (
    <Navigate
      to="/orgs/$org_slug/settings/general"
      params={{ org_slug: orgSlug }}
      search={{ tab: 'runtime' }}
      replace
    />
  )
}

export interface OrganizationSettingsActionState {
  disabled: boolean
  hasChanges: boolean
  pending: boolean
}

type RuntimeFieldErrors = Partial<Record<keyof OrganizationRuntimeOverrideValues, string>>

const queryHistoryModeOptions: { value: QueryHistoryMode; label: string }[] = [
  { value: 'backend', label: 'Server' },
  { value: 'local', label: 'Local (browser only)' },
  { value: 'off', label: 'Off' },
]

const queryFavoritesModeOptions: { value: QueryFavoritesMode; label: string }[] = [
  { value: 'backend', label: 'Server' },
  { value: 'local', label: 'Local (browser only)' },
  { value: 'off', label: 'Off' },
]

interface RuntimeUnits {
  queryMaxResultBytes: ByteUnit
  exportsSyncMaxBytes: ByteUnit
  exportsBackgroundMaxBytes: ByteUnit
}

function unitsFromForm(form: RuntimeSettingsFormState): RuntimeUnits {
  return {
    queryMaxResultBytes: bytesToSize(form.queryMaxResultBytes.value).unit,
    exportsSyncMaxBytes: bytesToSize(form.exportsSyncMaxBytes.value).unit,
    exportsBackgroundMaxBytes: bytesToSize(form.exportsBackgroundMaxBytes.value).unit,
  }
}

export function OrganizationRuntimeSettingsPanel({
  orgSlug,
  formId,
  onActionStateChange,
}: {
  orgSlug: string
  formId: string
  onActionStateChange: (state: OrganizationSettingsActionState) => void
}) {
  const queryClient = useQueryClient()
  const settings = useQuery(orgRuntimeSettingsQueryOptions(orgSlug))
  const effectivePermissions = useQuery(orgEffectivePermissionsQueryOptions(orgSlug, 'org'))
  const [form, setForm] = useState<RuntimeSettingsFormState | null>(null)
  const [units, setUnits] = useState<RuntimeUnits | null>(null)
  const [fieldErrors, setFieldErrors] = useState<RuntimeFieldErrors>({})
  const [historyRowsRemainPrompt, setHistoryRowsRemainPrompt] = useState(false)
  const [favoritesRowsRemainPrompt, setFavoritesRowsRemainPrompt] = useState(false)

  const canWrite = hasPermission(effectivePermissions.data?.permissions, permission.orgWrite)

  useEffect(() => {
    if (!settings.data) return
    const nextForm = runtimeSettingsFormState(settings.data)
    setForm(nextForm)
    setUnits(unitsFromForm(nextForm))
  }, [settings.data])

  useEffect(() => {
    if (!settings.error) return
    if (isApiError(settings.error) && settings.error.code === 'settings_unavailable') return
    toast.error(errorMessage(settings.error, 'Failed to load data controls'))
  }, [settings.error])

  const updateSettings = useMutation({
    mutationFn: async () => {
      if (!settings.data || !form) throw new Error('Data controls are not loaded yet.')
      const patch = buildRuntimeSettingsPatch(form, settings.data.overrides)
      return updateOrgRuntimeSettings(orgSlug, patch)
    },
    onSuccess: async (updated) => {
      setFieldErrors({})
      const nextForm = runtimeSettingsFormState(updated)
      setForm(nextForm)
      setUnits(unitsFromForm(nextForm))
      toast.success('Data controls updated')
      queryClient.setQueryData(queryKeys.orgRuntimeSettings(orgSlug), updated)
      if (updated.query_history_rows_remain) setHistoryRowsRemainPrompt(true)
      if (updated.query_favorites_rows_remain) setFavoritesRowsRemainPrompt(true)
    },
    onError: (error) => {
      if (isApiError(error) && error.fieldErrors) {
        setFieldErrors(error.fieldErrors as RuntimeFieldErrors)
        return
      }
      toast.error(errorMessage(error, 'Failed to update data controls'))
    },
  })

  const clearHistory = useMutation({
    mutationFn: async () => clearOrgQueryHistory(orgSlug),
    onSuccess: () => {
      setHistoryRowsRemainPrompt(false)
      toast.success('Query history cleared')
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to clear query history'))
    },
  })

  const clearFavorites = useMutation({
    mutationFn: async () => clearOrgQueryFavorites(orgSlug),
    onSuccess: () => {
      setFavoritesRowsRemainPrompt(false)
      toast.success('Query favorites cleared')
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to clear query favorites'))
    },
  })

  const hasChanges = Boolean(
    form && settings.data && hasRuntimeSettingsChanges(form, settings.data.overrides),
  )
  const disabled = !canWrite || updateSettings.isPending

  useEffect(() => {
    onActionStateChange({
      disabled: disabled || !form || !settings.data,
      hasChanges,
      pending: updateSettings.isPending,
    })
  }, [disabled, form, hasChanges, onActionStateChange, settings.data, updateSettings.isPending])

  if (settings.isLoading) {
    return <RoutePending />
  }

  if (isApiError(settings.error) && settings.error.code === 'settings_unavailable') {
    return (
      <div className="flex flex-col gap-4">
        <Alert variant="destructive">
          <AlertTitle>Settings unavailable</AlertTitle>
          <AlertDescription>
            Runtime settings are temporarily unavailable. Try again shortly.
          </AlertDescription>
        </Alert>
      </div>
    )
  }

  if (settings.isError || !settings.data || !form || !units) {
    return <p className="text-muted-foreground">Failed to load data controls.</p>
  }

  const { constraints, overrides, effective } = settings.data
  const patch = buildRuntimeSettingsPatch(form, overrides)
  const savedBounds = { min: 0, max: undefined }

  function savedNote<K extends keyof OrganizationRuntimeOverrideValues>(
    key: K,
    format: (value: NonNullable<OrganizationRuntimeOverrideValues[K]>) => string,
  ) {
    const saved = overrides[key]
    const applied = effective[key]
    if (key in patch || saved == null || saved === applied) return
    const reason =
      typeof applied === 'number'
        ? `The instance limit of ${format(applied)} applies.`
        : 'Off for the whole instance.'
    return { id: `${formId}-${key}`, text: `Saved: ${format(saved)}. ${reason}` }
  }

  const rows = savedNote('query_max_result_rows', (n) => `${n.toLocaleString()} rows`)
  const bytes = savedNote('query_max_result_bytes', formatBytesValue)
  const sync = savedNote('exports_sync_max_bytes', formatBytesValue)
  const background = savedNote('exports_background_max_bytes', (n) =>
    n === 0 ? 'Unlimited' : formatBytesValue(n),
  )
  const revisions = savedNote('file_revisions_enabled', (value) => (value ? 'Enabled' : 'Disabled'))
  const latest = savedNote('file_revisions_keep_latest', (n) => `${n.toLocaleString()} revisions`)
  const history = savedNote(
    'query_history_mode',
    (mode) => queryHistoryModeOptions.find((o) => o.value === mode)?.label ?? mode,
  )
  const retention = savedNote(
    'query_history_retention_count',
    (n) => `${n.toLocaleString()} entries`,
  )
  const favorites = savedNote(
    'query_favorites_mode',
    (mode) => queryFavoritesModeOptions.find((o) => o.value === mode)?.label ?? mode,
  )
  const fileRevisionsDisabled = disabled || !constraints.file_revisions_available

  function updateForm<K extends keyof RuntimeSettingsFormState>(
    field: K,
    value: RuntimeSettingsFormState[K],
  ) {
    setForm((current) => (current ? { ...current, [field]: value } : current))
    setFieldErrors((current) => ({
      ...current,
      [runtimeFormFieldToApiField[field]]: undefined,
    }))
  }

  function submitSettings(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    void updateSettings.mutateAsync().catch(() => {})
  }

  return (
    <div className="flex flex-col gap-6">
      <form id={formId} className="flex flex-col gap-6" onSubmit={submitSettings}>
        <Card>
          <CardHeader className="border-b border-border">
            <CardTitle>Query &amp; Export Limits</CardTitle>
            <CardDescription>
              Bound how much data a query or export can return for this organization.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col divide-y divide-border">
            <OverrideField
              label="Query row limit"
              description="Maximum rows returned by a single query."
              overridden={form.queryMaxResultRows.overridden}
              disabled={disabled}
              onReset={() =>
                updateForm('queryMaxResultRows', {
                  ...form.queryMaxResultRows,
                  overridden: false,
                  value: constraints.query_max_result_rows_max,
                })
              }
              limitText={`${constraints.query_max_result_rows_max.toLocaleString()} rows`}
              limitDescription="This fixed number is the instance-wide maximum. The organization can use the same or a lower row limit."
              note={rows}
              error={fieldErrors.query_max_result_rows}
            >
              <Input
                aria-label="Query row limit"
                aria-describedby={rows?.id}
                aria-invalid={Boolean(fieldErrors.query_max_result_rows) || undefined}
                type="number"
                min={1}
                max={constraints.query_max_result_rows_max}
                {...(rows && savedBounds)}
                step={1}
                value={form.queryMaxResultRows.value}
                disabled={disabled}
                onChange={(event) => {
                  const next = event.target.valueAsNumber
                  updateForm('queryMaxResultRows', {
                    ...form.queryMaxResultRows,
                    overridden: true,
                    value: Number.isFinite(next) ? next : 0,
                  })
                }}
              />
            </OverrideField>

            <OverrideField
              label="Query byte limit"
              description="Maximum result size returned by a single query."
              overridden={form.queryMaxResultBytes.overridden}
              disabled={disabled}
              onReset={() =>
                updateForm('queryMaxResultBytes', {
                  ...form.queryMaxResultBytes,
                  overridden: false,
                  value: constraints.query_max_result_bytes_max,
                })
              }
              limitText={formatBytesValue(constraints.query_max_result_bytes_max)}
              limitDescription="This fixed value is the instance-wide maximum result size. The organization can only choose a smaller limit."
              note={bytes}
              error={fieldErrors.query_max_result_bytes}
            >
              <UnitInputField
                label="Query byte limit"
                describedBy={bytes?.id}
                error={Boolean(fieldErrors.query_max_result_bytes)}
                amount={bytesInUnit(form.queryMaxResultBytes.value, units.queryMaxResultBytes)}
                unit={units.queryMaxResultBytes}
                options={byteUnitOptions}
                disabled={disabled}
                min={bytesInUnit(1, units.queryMaxResultBytes)}
                max={bytesInUnit(constraints.query_max_result_bytes_max, units.queryMaxResultBytes)}
                {...(bytes && savedBounds)}
                onAmountChange={(amount) =>
                  updateForm('queryMaxResultBytes', {
                    ...form.queryMaxResultBytes,
                    overridden: true,
                    value: sizeToBytes(amount, units.queryMaxResultBytes),
                  })
                }
                onUnitChange={(unit) =>
                  setUnits((current) =>
                    current ? { ...current, queryMaxResultBytes: unit } : current,
                  )
                }
              />
            </OverrideField>

            <OverrideField
              label="Synchronous export limit"
              description="Maximum size for an export completed inline within the request."
              overridden={form.exportsSyncMaxBytes.overridden}
              disabled={disabled}
              onReset={() =>
                updateForm('exportsSyncMaxBytes', {
                  ...form.exportsSyncMaxBytes,
                  overridden: false,
                  value: constraints.exports_sync_max_bytes_max,
                })
              }
              limitText={formatBytesValue(constraints.exports_sync_max_bytes_max)}
              limitDescription="This fixed value is the instance-wide maximum synchronous export size. The organization can only choose a smaller limit."
              note={sync}
              error={fieldErrors.exports_sync_max_bytes}
            >
              <UnitInputField
                label="Synchronous export limit"
                describedBy={sync?.id}
                error={Boolean(fieldErrors.exports_sync_max_bytes)}
                amount={bytesInUnit(form.exportsSyncMaxBytes.value, units.exportsSyncMaxBytes)}
                unit={units.exportsSyncMaxBytes}
                options={byteUnitOptions}
                disabled={disabled}
                min={bytesInUnit(1, units.exportsSyncMaxBytes)}
                max={bytesInUnit(constraints.exports_sync_max_bytes_max, units.exportsSyncMaxBytes)}
                {...(sync && savedBounds)}
                onAmountChange={(amount) =>
                  updateForm('exportsSyncMaxBytes', {
                    ...form.exportsSyncMaxBytes,
                    overridden: true,
                    value: sizeToBytes(amount, units.exportsSyncMaxBytes),
                  })
                }
                onUnitChange={(unit) =>
                  setUnits((current) =>
                    current ? { ...current, exportsSyncMaxBytes: unit } : current,
                  )
                }
              />
            </OverrideField>

            <OverrideField
              label="Background export limit"
              description={
                constraints.exports_background_max_bytes_max === 0
                  ? 'Maximum size for an export processed as a background job. 0 means unlimited.'
                  : 'Maximum size for an export processed as a background job.'
              }
              overridden={form.exportsBackgroundMaxBytes.overridden}
              disabled={disabled}
              onReset={() =>
                updateForm('exportsBackgroundMaxBytes', {
                  ...form.exportsBackgroundMaxBytes,
                  overridden: false,
                  value: constraints.exports_background_max_bytes_max,
                })
              }
              limitText={
                constraints.exports_background_max_bytes_max === 0
                  ? 'Unlimited'
                  : formatBytesValue(constraints.exports_background_max_bytes_max)
              }
              limitDescription="This fixed value is the instance-wide background export limit. A finite instance limit cannot be relaxed by the organization."
              note={background}
              error={fieldErrors.exports_background_max_bytes}
            >
              <UnitInputField
                label="Background export limit"
                describedBy={background?.id}
                error={Boolean(fieldErrors.exports_background_max_bytes)}
                amount={bytesInUnit(
                  form.exportsBackgroundMaxBytes.value,
                  units.exportsBackgroundMaxBytes,
                )}
                unit={units.exportsBackgroundMaxBytes}
                options={byteUnitOptions}
                disabled={disabled}
                min={
                  constraints.exports_background_max_bytes_max === 0
                    ? 0
                    : bytesInUnit(1, units.exportsBackgroundMaxBytes)
                }
                max={
                  constraints.exports_background_max_bytes_max === 0
                    ? undefined
                    : bytesInUnit(
                        constraints.exports_background_max_bytes_max,
                        units.exportsBackgroundMaxBytes,
                      )
                }
                {...(background && savedBounds)}
                onAmountChange={(amount) =>
                  updateForm('exportsBackgroundMaxBytes', {
                    ...form.exportsBackgroundMaxBytes,
                    overridden: true,
                    value: sizeToBytes(amount, units.exportsBackgroundMaxBytes),
                  })
                }
                onUnitChange={(unit) =>
                  setUnits((current) =>
                    current ? { ...current, exportsBackgroundMaxBytes: unit } : current,
                  )
                }
              />
            </OverrideField>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="border-b border-border">
            <CardTitle>File Revisions</CardTitle>
            <CardDescription>
              Keep prior revisions of saved workspace files for this organization.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col divide-y divide-border">
            <OverrideField
              label="Enable file revisions"
              description="Organizations can only further restrict this; it cannot be enabled here if disabled at the instance level."
              overridden={form.fileRevisionsEnabled.overridden}
              disabled={disabled}
              onReset={() =>
                updateForm('fileRevisionsEnabled', {
                  ...form.fileRevisionsEnabled,
                  overridden: false,
                  value: constraints.file_revisions_available,
                })
              }
              limitText={constraints.file_revisions_available ? 'Enabled' : 'Disabled'}
              limitDescription="This fixed state comes from the instance setting. The organization may disable revisions, but cannot enable them when the instance has disabled them."
              note={revisions}
              error={fieldErrors.file_revisions_enabled}
            >
              <div className="flex items-center gap-2 text-sm">
                <Checkbox
                  aria-label="File revisions enabled"
                  aria-describedby={revisions?.id}
                  checked={form.fileRevisionsEnabled.value}
                  disabled={fileRevisionsDisabled}
                  onCheckedChange={(checked) =>
                    updateForm('fileRevisionsEnabled', {
                      ...form.fileRevisionsEnabled,
                      overridden: true,
                      value: checked === true,
                    })
                  }
                />
                {form.fileRevisionsEnabled.value ? 'Enabled' : 'Disabled'}
              </div>
            </OverrideField>

            <OverrideField
              label="Revisions to keep"
              description="Maximum stored revisions per file."
              overridden={form.fileRevisionsKeepLatest.overridden}
              disabled={disabled}
              onReset={() =>
                updateForm('fileRevisionsKeepLatest', {
                  ...form.fileRevisionsKeepLatest,
                  overridden: false,
                  value: constraints.file_revisions_keep_latest_max,
                })
              }
              limitText={`${constraints.file_revisions_keep_latest_max.toLocaleString()} revisions`}
              limitDescription="This fixed number is the instance-wide maximum. The organization can retain the same or fewer revisions per file."
              note={latest}
              error={fieldErrors.file_revisions_keep_latest}
            >
              <Input
                aria-label="Revisions to keep"
                aria-describedby={latest?.id}
                aria-invalid={Boolean(fieldErrors.file_revisions_keep_latest) || undefined}
                type="number"
                min={0}
                max={constraints.file_revisions_keep_latest_max}
                {...(latest && savedBounds)}
                step={1}
                value={form.fileRevisionsKeepLatest.value}
                disabled={fileRevisionsDisabled}
                onChange={(event) => {
                  const next = event.target.valueAsNumber
                  updateForm('fileRevisionsKeepLatest', {
                    ...form.fileRevisionsKeepLatest,
                    overridden: true,
                    value: Number.isFinite(next) ? next : 0,
                  })
                }}
              />
            </OverrideField>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="border-b border-border">
            <CardTitle>Query History &amp; Favorites</CardTitle>
            <CardDescription>
              Control how run queries and saved favorites are stored for this organization.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col divide-y divide-border">
            <OverrideField
              label="Query history mode"
              description="Where executed queries are recorded: server (persisted), local (browser only), or off."
              overridden={form.queryHistoryMode.overridden}
              disabled={disabled}
              onReset={() =>
                updateForm('queryHistoryMode', {
                  ...form.queryHistoryMode,
                  overridden: false,
                  value: 'backend',
                })
              }
              limitText="Instance default applies when not overridden."
              limitDescription="The organization can only choose a mode the instance allows."
              note={history}
              error={fieldErrors.query_history_mode}
            >
              <Select
                value={form.queryHistoryMode.value}
                onValueChange={(value) =>
                  updateForm('queryHistoryMode', {
                    ...form.queryHistoryMode,
                    overridden: true,
                    value: value as QueryHistoryMode,
                  })
                }
                disabled={disabled}
              >
                <SelectTrigger
                  aria-label="Query history mode"
                  aria-describedby={history?.id}
                  aria-invalid={Boolean(fieldErrors.query_history_mode) || undefined}
                  className="w-full"
                >
                  <SelectValue>
                    {queryHistoryModeOptions.find(
                      (option) => option.value === form.queryHistoryMode.value,
                    )?.label ?? form.queryHistoryMode.value}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    {queryHistoryModeOptions.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {option.label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </OverrideField>

            <OverrideField
              label="Query history retention"
              description="Maximum stored query history entries per connection."
              overridden={form.queryHistoryRetentionCount.overridden}
              disabled={disabled}
              onReset={() =>
                updateForm('queryHistoryRetentionCount', {
                  ...form.queryHistoryRetentionCount,
                  overridden: false,
                  value: constraints.query_history_retention_count_max,
                })
              }
              limitText={`${constraints.query_history_retention_count_max.toLocaleString()} entries`}
              limitDescription="This fixed number is the instance-wide maximum. The organization can retain the same or fewer entries."
              note={retention}
              error={fieldErrors.query_history_retention_count}
            >
              <Input
                aria-label="Query history retention"
                aria-describedby={retention?.id}
                aria-invalid={Boolean(fieldErrors.query_history_retention_count) || undefined}
                type="number"
                min={1}
                max={constraints.query_history_retention_count_max}
                {...(retention && savedBounds)}
                step={1}
                value={form.queryHistoryRetentionCount.value}
                disabled={disabled}
                onChange={(event) => {
                  const next = event.target.valueAsNumber
                  updateForm('queryHistoryRetentionCount', {
                    ...form.queryHistoryRetentionCount,
                    overridden: true,
                    value: Number.isFinite(next) ? next : 0,
                  })
                }}
              />
            </OverrideField>

            <OverrideField
              label="Query favorites mode"
              description="Where saved query favorites are stored: server (persisted), local (browser only), or off."
              overridden={form.queryFavoritesMode.overridden}
              disabled={disabled}
              onReset={() =>
                updateForm('queryFavoritesMode', {
                  ...form.queryFavoritesMode,
                  overridden: false,
                  value: 'backend',
                })
              }
              limitText="Instance default applies when not overridden."
              limitDescription="The organization can only choose a mode the instance allows."
              note={favorites}
              error={fieldErrors.query_favorites_mode}
            >
              <Select
                value={form.queryFavoritesMode.value}
                onValueChange={(value) =>
                  updateForm('queryFavoritesMode', {
                    ...form.queryFavoritesMode,
                    overridden: true,
                    value: value as QueryFavoritesMode,
                  })
                }
                disabled={disabled}
              >
                <SelectTrigger
                  aria-label="Query favorites mode"
                  aria-describedby={favorites?.id}
                  aria-invalid={Boolean(fieldErrors.query_favorites_mode) || undefined}
                  className="w-full"
                >
                  <SelectValue>
                    {queryFavoritesModeOptions.find(
                      (option) => option.value === form.queryFavoritesMode.value,
                    )?.label ?? form.queryFavoritesMode.value}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    {queryFavoritesModeOptions.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {option.label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </OverrideField>
          </CardContent>
        </Card>

        {!canWrite ? (
          <p className="text-xs text-muted-foreground">
            You need organization write permission to change data controls.
          </p>
        ) : null}
      </form>

      <AlertDialog open={historyRowsRemainPrompt} onOpenChange={setHistoryRowsRemainPrompt}>
        <AlertDialogContent size="sm">
          <AlertDialogHeader>
            <AlertDialogTitle>Query history rows remain</AlertDialogTitle>
            <AlertDialogDescription>
              This organization stopped keeping query history on the server, but past entries are
              still stored. You can wipe them now or keep them for later.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel variant="ghost" disabled={clearHistory.isPending}>
              Keep for now
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={clearHistory.isPending}
              onClick={() => clearHistory.mutate()}
            >
              Wipe now
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog open={favoritesRowsRemainPrompt} onOpenChange={setFavoritesRowsRemainPrompt}>
        <AlertDialogContent size="sm">
          <AlertDialogHeader>
            <AlertDialogTitle>Query favorites rows remain</AlertDialogTitle>
            <AlertDialogDescription>
              This organization stopped keeping query favorites on the server, but saved favorites
              are still stored. You can wipe them now or keep them for later.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel variant="ghost" disabled={clearFavorites.isPending}>
              Keep for now
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={clearFavorites.isPending}
              onClick={() => clearFavorites.mutate()}
            >
              Wipe now
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

const runtimeFormFieldToApiField: Record<
  keyof RuntimeSettingsFormState,
  keyof OrganizationRuntimeOverrideValues
> = {
  queryMaxResultRows: 'query_max_result_rows',
  queryMaxResultBytes: 'query_max_result_bytes',
  exportsSyncMaxBytes: 'exports_sync_max_bytes',
  exportsBackgroundMaxBytes: 'exports_background_max_bytes',
  fileRevisionsEnabled: 'file_revisions_enabled',
  fileRevisionsKeepLatest: 'file_revisions_keep_latest',
  queryHistoryMode: 'query_history_mode',
  queryHistoryRetentionCount: 'query_history_retention_count',
  queryFavoritesMode: 'query_favorites_mode',
}
