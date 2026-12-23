import { createContext, useContext } from 'react'
import { createStore, useStore } from 'zustand'
import { persist, createJSONStorage } from 'zustand/middleware'
import { get as idbGet } from 'idb-keyval'
import type { ExplainMode } from '#/lib/api/queries/database'
import type {
  Connection,
  CursorStopper,
  ObjectRef,
  ResultSet,
  StoppedCursor,
  TransactionMode,
  UnsafeStatement,
  Workspace,
  WorkspaceFile,
} from '#/lib/api/types'
import type { CancelEffect } from './cancelEffect'
import { stopResult } from './cursorPaging'
import { makeRoleGatedStorage, electPrimary, type WindowRole } from './windowRole'
import {
  createGroup,
  addTab,
  removeTab,
  removeTabFromGroup,
  setActive,
  setActiveInGroup,
  moveTabBetweenGroups,
  splitGroup,
  splitToEdge,
  placeTabAtEdge,
  findGroup,
  firstGroup,
  allGroups,
  migrateToLayout,
  type LayoutNode,
  type SplitDirection,
} from './ideLayout'

// ─── Types ─────────────────────────────────────────────────────────────────────

export type QueryResult =
  | { status: 'idle' }
  | { status: 'pending'; sql: string }
  | { status: 'running'; sql: string }
  | {
      status: 'ok'
      data: ResultSet
      durationMs: number
      sql: string
      connectionId?: number
      isFetchingNextPage?: boolean
      cursorMessage?: string
      /** Set when other work in the transaction stopped the query before all
       *  rows were loaded. */
      stoppedBy?: CursorStopper
      /** Duration of the most recently fetched cursor page, set once a
       *  second page has been merged in. Lets the status bar show the
       *  latest page's cost alongside the cumulative `durationMs`. */
      lastPageDurationMs?: number
    }
  | { status: 'error'; message: string; sql: string }
  | {
      status: 'cancelled'
      sql: string
      /** Set when the database did not confirm that it stopped the statement,
       *  so it may still be running there. */
      unconfirmed?: true
      /** What the cancel ended besides the query. */
      effect?: CancelEffect
    }
  | { status: 'skipped'; sql: string }

/** A run paused because the backend refused a statement that looks unsafe, such
 *  as an UPDATE or DELETE with no WHERE clause. It carries everything needed to
 *  resume, so any component can confirm or dismiss it, not only the one that
 *  started it. */
export type PendingUnsafeQuery = {
  /** The statement waiting for confirmation: `sqls[statementIndex]`. */
  sql: string
  statements: UnsafeStatement[]
  runId: string
  statementIndex: number
  sqls: string[]
  /** The connection the run started on; the tab may have moved to another since. */
  connectionId: number
  explain?: ExplainMode
}

/** One execution of a query or Run All batch, holding one result per statement.
 *  Tabs keep a bounded history of runs (see resultRunHistory.ts) so switching
 *  back to an earlier run's tab still shows its results. */
export type ResultRun = {
  id: string
  /** The tab this run was executed from. Runs are still stored per-tab in
   *  `resultRuns`, but carry their own origin tab id so the results panel can
   *  find/act on a run (select, close, pin) while showing a cross-tab view
   *  (see resultsPanelMode / resultRunFilter.ts). */
  tabId: string
  results: QueryResult[]
  selectedIndex: number
  createdAt: number
  connectionId?: number
  /** Pinned runs are exempt from bulk-close actions (others/right/left) and
   *  from history-cap eviction — see resultTabMenu.ts and resultRunHistory.ts. */
  pinned?: boolean
}

/** How the results panel scopes which runs it shows relative to the focused
 *  editor tab — see resultRunFilter.ts for the filtering logic. */
export type ResultsPanelMode = 'shared' | 'per-connection' | 'per-editor'

const TERMINAL_STATUSES: ReadonlySet<QueryResult['status']> = new Set([
  'ok',
  'error',
  'cancelled',
  'skipped',
])

/** Appends " (n)" when `title` collides with an existing console tab title,
 *  so opening a console for the same connection twice doesn't yield two
 *  identically named tabs. */
export function dedupeConsoleTitle(title: string, existingTitles: string[]): string {
  if (!existingTitles.includes(title)) return title
  let n = 2
  while (existingTitles.includes(`${title} (${n})`)) n++
  return `${title} (${n})`
}

/**
 * Returns `list` with every entry from `fromIndex` onward marked `skipped`,
 * unless it already reached a terminal status.
 */
function skipFromIndex(list: QueryResult[], fromIndex: number): QueryResult[] {
  return list.map((entry, i) =>
    i >= fromIndex && !TERMINAL_STATUSES.has(entry.status)
      ? { status: 'skipped' as const, sql: 'sql' in entry ? entry.sql : '' }
      : entry,
  )
}

export type TabKind = 'scratch' | 'file' | 'connection' | 'object' | 'diagram'

export type EditorTab = {
  id: string
  workspaceId: number
  title: string
  kind: TabKind
  subtitle?: string
  connectionId?: number
  driver?: string
  fileId?: number
  /** Original workspace-file metadata used to select a purpose-built viewer. */
  fileMediaType?: string
  fileKind?: string
  fileSizeBytes?: number
  /** Set for `object` tabs: the qualified database object this tab views. */
  objectRef?: ObjectRef
  /** Set for `diagram` tabs: what the ER diagram is anchored to. */
  diagramTarget?: import('./schema-diagram/diagramTab').DiagramTarget
  etag?: string
  isDirty?: boolean
  content: string
  /** Canonical Y.js initial state (number[] so it survives JSON persist).
   *  Set once at creation time by the opening window; applied by all windows
   *  to guarantee identical Y.js histories and correct incremental sync. */
  yState?: number[]
  /** Current Y.js state snapshot, updated alongside tab.content on each
   *  debounced write. On page reload this is used to restore the Y.Doc so
   *  unsaved console edits and dirty file edits survive a browser refresh. */
  ySnapshot?: number[]
}

export type IdeState = {
  activeWorkspaceId?: number
  maximizedPane: 'editor' | 'results' | null
  /** Active sidebar/page activity id (see ideActivities). */
  activeActivityId: string
  sidebarCollapsed: boolean
  /** Open tab id in the bottom panel (see bottomPanels); null when the panel is closed. */
  activeBottomPanelId: string | null
  /** Whether the leftmost activity rail shows icon+label rows and the brand wordmark. Persisted. */
  activityBarExpanded: boolean
  /** Per-workspace editor layout tree (split groups + their tab lists). */
  layout: Record<number, LayoutNode>
  /** Focused group id per workspace — drives which group Run/Save/results target. */
  activeGroupId: Record<number, string>
  /** Highlighted connection row in the explorer sidebar, per workspace. Persisted
   *  so it survives a tab switch or reload instead of resetting on remount. */
  selectedConnectionId: Record<number, number | null>
  /** Tab + source group currently being dragged (transient; drives edge-split drop zones). */
  draggingTab: { tabId: string; fromGroupId: string } | null
  /** Transient per-connection connect status (not persisted): 'connecting' or an error. */
  connectionStatus: Record<number, 'connecting' | { error: string }>
  /** Persisted expansion of explorer nodes, keyed `env:<id>` / `conn:<id>` / `folder:<id>`. */
  expandedNodes: Record<string, boolean>
  /** `${groupId}:${tabId}` of an editor that should grab keyboard focus once mounted (after a split). */
  focusEditorRequest: string | null
  /** A line/column jump requested by search, applied by the matching SqlEditor once its view is registered. */
  pendingJump: { tabId: string; line: number; column: number } | null
  tabs: EditorTab[]
  /** Database session IDs keyed by connectionId. An entry means the backend has an open database session for this account. */
  sessions: Record<number, string>
  /** The connection the user disconnected last in this window; a new object for
   *  each Disconnect. storeSync passes it on to the other windows. Not persisted. */
  lastDisconnect: { connectionId: number } | null
  /** Bounded run history per tab ID — each run holds one result per statement.
   *  Fully ephemeral: never persisted to IndexedDB and reset on reload. */
  resultRuns: Record<string, ResultRun[]>
  /** Which run's results the results pane shows, keyed by tabId. Not persisted. */
  selectedRunId: Record<string, string>
  /** Which run to show in 'shared' mode. Not persisted (references ephemeral resultRuns). */
  sharedSelectedRunId?: string
  /** Which run to show in 'per-connection' mode, keyed by connectionId. Not persisted. */
  connectionSelectedRunId: Record<number, string>
  /** How the results panel scopes runs relative to the focused editor tab.
   *  Persisted — this is a durable user preference, unlike the ephemeral run state above. */
  resultsPanelMode: ResultsPanelMode
  /** Tabs with an in-flight query. Not persisted to IndexedDB. */
  runningTabs: Record<string, boolean>
  /** AbortControllers for in-flight fetch requests, keyed by tabId. Not persisted. */
  abortControllers: Record<string, AbortController>
  /** Queries refused as unsafe pending explicit confirmation, keyed by tabId. Not persisted. */
  pendingConfirmations: Record<string, PendingUnsafeQuery>
  /** Connection-keyed transaction mode/state, because every
   *  tab on a connection shares one database session and its transaction. Not
   *  persisted — hydrated from the backend on connect/reconnect. */
  transactions: Record<number, TransactionState>
  /** Diagram tabs explicitly opened since the page loaded, keyed by tab id. Not persisted. */
  diagramLoadRequested: Record<string, boolean>
}

/** The `expandedNodes` key of a connection's schema tree. */
export function connectionNodeKey(connectionId: number): string {
  return `conn:${connectionId}`
}

export type IdeActions = {
  setActiveWorkspace: (workspaceId: number) => void
  openTab: (tab: EditorTab) => void
  openTabToSide: (tab: EditorTab) => void
  ensureTab: (tab: EditorTab) => void
  requestDiagramLoad: (tabId: string) => void
  closeTab: (tabId: string) => void
  /** Renames the open tab for a file (title + subtitle), preserving all other tab state. */
  renameTabByFileId: (fileId: number, name: string) => void
  /** Close one pane's instance of a tab; releases the tab only when no group still holds it. */
  closeTabInstance: (groupId: string, tabId: string) => void
  /** Activate a tab within a specific group and focus that group. */
  setActiveTab: (groupId: string, tabId: string) => void
  /** Move a tab instance from one group to another (or reorder within a group) by drag. */
  moveTab: (
    fromGroupId: string,
    draggedTabId: string,
    toGroupId: string,
    targetTabId: string,
    position: 'before' | 'after',
  ) => void
  /** Focus a group (drives Run/Save/results target). */
  focusGroup: (workspaceId: number, groupId: string) => void
  /** Duplicate a group's tab into a new group beside it in the given direction. */
  splitActiveTab: (
    workspaceId: number,
    groupId: string,
    tabId: string,
    direction: SplitDirection,
  ) => void
  /** Duplicate a tab into a new group at the left/right editor edge (edge drop). */
  splitTabToEdge: (workspaceId: number, tabId: string, side: 'left' | 'right') => void
  /** Persist a split node's child sizes after a resize. */
  setSplitSizes: (workspaceId: number, splitId: string, sizes: number[]) => void
  /** Track the tab + source group being dragged (transient drag UI state). */
  setDraggingTab: (drag: { tabId: string; fromGroupId: string } | null) => void
  /** Set (or clear, with null) a connection's transient connect status. */
  setConnectionStatus: (
    connectionId: number,
    status: 'connecting' | { error: string } | null,
  ) => void
  /** Persist a node's expanded state. */
  setNodeExpanded: (key: string, expanded: boolean) => void
  /** Collapse every remembered explorer node. */
  collapseAllNodes: () => void
  /** Request (or clear) keyboard focus for a specific editor pane. */
  setFocusEditorRequest: (key: string | null) => void
  /** Request (or clear) a line/column jump for a specific tab's editor. */
  setPendingJump: (jump: { tabId: string; line: number; column: number } | null) => void
  clearPendingJump: () => void
  updateTabContent: (tabId: string, content: string, ySnapshot?: number[]) => void
  updateTabEtag: (tabId: string, etag: string) => void
  setTabConnection: (tabId: string, connectionId: number, driver?: string) => void
  setMaximizedPane: (pane: IdeState['maximizedPane']) => void
  setActiveActivity: (activityId: string) => void
  setSidebarCollapsed: (collapsed: boolean) => void
  setActiveBottomPanel: (panelId: string | null) => void
  setActivityBarExpanded: (expanded: boolean) => void
  /** Sets (or clears, with null) the highlighted connection for a workspace's explorer. */
  setSelectedConnectionId: (workspaceId: number, connectionId: number | null) => void
  setSession: (connectionId: number, sessionId: string) => void
  /** Forgets a database session that ended by itself (expired, revoked, or lost
   *  in a server restart). The schema tree stays open with its cached objects. */
  clearSession: (connectionId: number) => void
  /** Forgets a database session that the user ended with Disconnect, and
   *  collapses the connection's schema tree. */
  disconnectSession: (connectionId: number) => void
  /** Reconcile the database sessions map with authoritative backend data. When
   *  `scopeConnectionIds` is given, only those connections' entries are
   *  replaced (the backend lists sessions per workspace, and connections in
   *  other workspaces must keep their sessions); otherwise the whole map is
   *  replaced. */
  syncSessions: (backendSessions: Record<number, string>, scopeConnectionIds?: number[]) => void
  /** Starts a new run with one pending entry per statement, appends it to the
   *  tab's run history, and selects it. Returns the new run's id. */
  beginRun: (tabId: string, sqls: string[], connectionId?: number) => string
  /** Removes the given (already-evicted) runs from a tab's history. */
  evictRuns: (tabId: string, runIds: string[]) => void
  /** Updates one statement's result within a specific run, without touching others. */
  setRunStatementResult: (tabId: string, runId: string, index: number, result: QueryResult) => void
  /** Marks every entry in a run from `fromIndex` onward `skipped`, if not already terminal. */
  markRunRemainingSkipped: (tabId: string, runId: string, fromIndex: number) => void
  setTabRunning: (tabId: string, running: boolean) => void
  setTabController: (tabId: string, controller: AbortController | null) => void
  setPendingConfirmation: (tabId: string, pending: PendingUnsafeQuery) => void
  clearPendingConfirmation: (tabId: string) => void
  /** Clears a paused confirmation and marks the rest of that run skipped. */
  abandonPendingRunConfirmation: (tabId: string) => void
  /** Selects which run's results the results pane displays. */
  setSelectedRun: (tabId: string, runId: string) => void
  /** Selects which run 'shared' mode shows. */
  setSharedSelectedRun: (runId: string) => void
  /** Selects which run 'per-connection' mode shows for a given connection. */
  setConnectionSelectedRun: (connectionId: number, runId: string) => void
  setResultsPanelMode: (mode: ResultsPanelMode) => void
  /** Selects which statement's result is shown within one run. */
  setSelectedIndexInRun: (tabId: string, runId: string, index: number) => void
  /** Closes one run tab. Reselects the previous run, or the next one if the first closed. */
  closeRunTab: (tabId: string, runId: string) => void
  toggleRunPin: (tabId: string, runId: string) => void
  /** Opens a new numbered console tab. Pass yState (encoded Y.Doc) so all windows
   *  that receive this tab share the same canonical Y.js initial history.
   *  Pass connectionId to pre-select a connection on the new tab. Pass title to
   *  override the default "Console N" label (e.g. with the connection name). */
  openConsole: (
    workspace: Workspace,
    yState: number[],
    connectionId?: number,
    driver?: string,
    title?: string,
  ) => void
  /** Sets (or replaces) a connection's transaction state from a backend
   *  response, and marks the results that the response reports as stopped. */
  setTransactionState: (connectionId: number, state: TransactionState) => void
  /** Clears a connection's transaction state, e.g. on disconnect. */
  clearTransactionState: (connectionId: number) => void
}

// ─── Layout selectors ───────────────────────────────────────────────────────────

let _groupSeq = 0
const newGroupId = () => `grp-${Date.now().toString(36)}-${(_groupSeq++).toString(36)}`

let _runSeq = 0

/** Returns a workspace's layout + focused group id, creating an empty group if none exists. */
function ensureWorkspaceLayout(
  s: IdeState,
  workspaceId: number,
): { layout: LayoutNode; groupId: string } {
  const existing = s.layout[workspaceId]
  if (existing) {
    const focusedId = s.activeGroupId[workspaceId]
    const group = (focusedId ? findGroup(existing, focusedId) : undefined) ?? firstGroup(existing)
    return { layout: existing, groupId: group.id }
  }
  const group = createGroup(newGroupId(), [])
  return { layout: group, groupId: group.id }
}

function diagramLoadPatch(s: IdeState, tab: EditorTab): Partial<IdeState> {
  if (tab.kind !== 'diagram' || s.diagramLoadRequested[tab.id]) return {}
  return { diagramLoadRequested: { ...s.diagramLoadRequested, [tab.id]: true } }
}

/** The focused group's active tab id for a workspace (replaces the old activeTabIds[ws]). */
export function activeTabId(s: IdeState, workspaceId: number): string | undefined {
  const layout = s.layout[workspaceId]
  if (!layout) return undefined
  const focusedId = s.activeGroupId[workspaceId]
  const group = (focusedId ? findGroup(layout, focusedId) : undefined) ?? firstGroup(layout)
  return group?.activeTabId
}

export type ConnectionState =
  | { kind: 'connected' }
  | { kind: 'connecting' }
  | { kind: 'error'; message: string }
  | { kind: 'idle' }

export type TransactionState = {
  mode: TransactionMode
  open: boolean
  pendingStatements: number
  statements: string[]
  stoppedCursors?: StoppedCursor[]
  /** Cancelling a statement would close the database session and roll back
   *  uncommitted changes. */
  cancelDiscardsChanges?: boolean
}

/** What is known about a connection's transaction once its database session has
 *  ended. A new session starts in auto-commit mode, so the manual mode is
 *  remembered: `ensureSession` then refuses to run a statement that the user
 *  expects to be able to roll back. */
export function afterSessionEnded(previous: TransactionState | undefined): TransactionState {
  return {
    mode: previous?.mode ?? 'auto',
    open: false,
    pendingStatements: 0,
    statements: [],
  }
}

/** Marks the results whose query the server reports as stopped. */
function stoppedResultsPatch(
  s: IdeState,
  stoppedCursors: StoppedCursor[] | undefined,
): Partial<IdeState> {
  if (!stoppedCursors?.length) return {}
  const stopperOf = new Map(stoppedCursors.map((c) => [c.query_cursor_id, c.stopped_by]))
  let changed = false
  const stopIn = (run: ResultRun): ResultRun => ({
    ...run,
    results: run.results.map((result) => {
      if (result.status !== 'ok' || !result.data.query_cursor_id) return result
      const stoppedBy = stopperOf.get(result.data.query_cursor_id)
      if (!stoppedBy) return result
      changed = true
      return stopResult(result, stoppedBy)
    }),
  })
  const resultRuns = Object.fromEntries(
    Object.entries(s.resultRuns).map(([tabId, runs]) => [tabId, runs.map(stopIn)]),
  )
  return changed ? { resultRuns } : {}
}

/** A node's expanded state: the stored value, or `fallback` when there's no record. */
export function isNodeExpanded(
  nodes: Record<string, boolean>,
  key: string,
  fallback: boolean,
): boolean {
  return nodes[key] ?? fallback
}

/** Resolves a connection's display state from its (stable) inputs. Kept separate
 *  from a store selector so callers can select primitive/stable values and avoid
 *  re-render loops from returning a fresh object on every render. */
export function resolveConnectionState(
  hasSession: boolean,
  status: 'connecting' | { error: string } | undefined,
): ConnectionState {
  if (hasSession) return { kind: 'connected' }
  if (status === 'connecting') return { kind: 'connecting' }
  if (status && typeof status === 'object') return { kind: 'error', message: status.error }
  return { kind: 'idle' }
}

/** Resolves a connection's display state. A database session means connected,
 *  regardless of any prior error; otherwise the transient status decides. */
export function connectionState(s: IdeState, connectionId: number): ConnectionState {
  return resolveConnectionState(Boolean(s.sessions[connectionId]), s.connectionStatus[connectionId])
}

// ─── Store factory ─────────────────────────────────────────────────────────────

function ideStoreStorageKey(orgSlug: string, accountId: number) {
  return `sqlwarden.ide.${orgSlug}.${accountId}`
}

/** Reads the last-active workspace id straight out of IndexedDB, without
 *  instantiating a live store — creating one competes for the primary-window
 *  lock, which is unwanted for a one-shot redirect decision. */
export async function peekLastActiveWorkspaceId(
  orgSlug: string,
  accountId: number,
): Promise<number | undefined> {
  try {
    const raw = await idbGet<string>(ideStoreStorageKey(orgSlug, accountId))
    if (!raw) return undefined
    const parsed = JSON.parse(raw) as { state?: { activeWorkspaceId?: unknown } }
    const id = parsed.state?.activeWorkspaceId
    return typeof id === 'number' ? id : undefined
  } catch {
    return undefined
  }
}

export function createIdeStore(orgSlug: string, accountId: number, role: WindowRole = 'managed') {
  const storageKey = ideStoreStorageKey(orgSlug, accountId)
  // Ephemeral windows never persist; managed windows persist only while they hold
  // the primary lock (one window at a time).
  let isPrimary = false
  const canPersist = () => role === 'managed' && isPrimary

  const store = createStore<IdeState & IdeActions>()(
    persist(
      (set) => ({
        activeWorkspaceId: undefined,
        maximizedPane: null,
        activeActivityId: 'connections',
        sidebarCollapsed: false,
        activeBottomPanelId: 'results',
        activityBarExpanded: false,
        layout: {},
        activeGroupId: {},
        selectedConnectionId: {},
        draggingTab: null,
        focusEditorRequest: null,
        pendingJump: null,
        connectionStatus: {},
        expandedNodes: {},
        tabs: [],
        sessions: {},
        lastDisconnect: null,
        resultRuns: {},
        selectedRunId: {},
        sharedSelectedRunId: undefined,
        connectionSelectedRunId: {},
        resultsPanelMode: 'shared',
        runningTabs: {},
        abortControllers: {},
        pendingConfirmations: {},
        transactions: {},
        diagramLoadRequested: {},

        setActiveWorkspace: (id) => set({ activeWorkspaceId: id }),

        openTab: (tab) =>
          set((s) => {
            const exists = s.tabs.some((t) => t.id === tab.id)
            const { layout, groupId } = ensureWorkspaceLayout(s, tab.workspaceId)
            const nextLayout = setActive(addTab(layout, groupId, tab.id), tab.id)
            return {
              tabs: exists ? s.tabs : [...s.tabs, tab],
              layout: { ...s.layout, [tab.workspaceId]: nextLayout },
              activeGroupId: { ...s.activeGroupId, [tab.workspaceId]: groupId },
              ...diagramLoadPatch(s, tab),
            }
          }),

        openTabToSide: (tab) =>
          set((s) => {
            const exists = s.tabs.some((t) => t.id === tab.id)
            const { layout, groupId } = ensureWorkspaceLayout(s, tab.workspaceId)
            const nextTabs = exists ? s.tabs : [...s.tabs, tab]
            // A fresh/empty workspace has nothing to sit beside — open in place.
            if (!allGroups(layout).some((g) => g.tabIds.length > 0)) {
              return {
                tabs: nextTabs,
                layout: {
                  ...s.layout,
                  [tab.workspaceId]: setActive(addTab(layout, groupId, tab.id), tab.id),
                },
                activeGroupId: { ...s.activeGroupId, [tab.workspaceId]: groupId },
                ...diagramLoadPatch(s, tab),
              }
            }
            const { node, newGroupId: gid } = placeTabAtEdge(layout, tab.id, 'right', newGroupId())
            return {
              tabs: nextTabs,
              layout: { ...s.layout, [tab.workspaceId]: node },
              activeGroupId: { ...s.activeGroupId, [tab.workspaceId]: gid },
              focusEditorRequest: `${gid}:${tab.id}`,
              ...diagramLoadPatch(s, tab),
            }
          }),

        ensureTab: (tab) =>
          set((s) => {
            if (s.tabs.some((t) => t.id === tab.id)) return {}
            const { layout, groupId } = ensureWorkspaceLayout(s, tab.workspaceId)
            return {
              tabs: [...s.tabs, tab],
              layout: { ...s.layout, [tab.workspaceId]: addTab(layout, groupId, tab.id) },
              activeGroupId: {
                ...s.activeGroupId,
                [tab.workspaceId]: s.activeGroupId[tab.workspaceId] ?? groupId,
              },
              ...diagramLoadPatch(s, tab),
            }
          }),

        requestDiagramLoad: (tabId) =>
          set((s) => ({ diagramLoadRequested: { ...s.diagramLoadRequested, [tabId]: true } })),

        closeTab: (tabId) =>
          set((s) => {
            s.abortControllers[tabId]?.abort()
            const closedTab = s.tabs.find((t) => t.id === tabId)
            const nextTabs = s.tabs.filter((t) => t.id !== tabId)
            const { [tabId]: _r, ...nextRuns } = s.resultRuns
            const { [tabId]: _rt, ...nextRunning } = s.runningTabs
            const { [tabId]: _ac, ...nextControllers } = s.abortControllers
            const { [tabId]: _pc, ...nextPending } = s.pendingConfirmations
            const { [tabId]: _sr, ...nextSelected } = s.selectedRunId

            const patch = {
              tabs: nextTabs,
              resultRuns: nextRuns,
              runningTabs: nextRunning,
              abortControllers: nextControllers,
              pendingConfirmations: nextPending,
              selectedRunId: nextSelected,
            }
            if (!closedTab) return patch

            const ws = closedTab.workspaceId
            const layout = s.layout[ws]
            if (!layout) return patch
            const nextLayout = removeTab(layout, tabId)
            const focused = s.activeGroupId[ws]
            const stillThere = focused && findGroup(nextLayout, focused)
            return {
              ...patch,
              layout: { ...s.layout, [ws]: nextLayout },
              activeGroupId: {
                ...s.activeGroupId,
                [ws]: stillThere ? focused : firstGroup(nextLayout).id,
              },
            }
          }),

        renameTabByFileId: (fileId, name) =>
          set((s) => ({
            tabs: s.tabs.map((t) =>
              t.kind === 'file' && t.fileId === fileId ? { ...t, title: name, subtitle: name } : t,
            ),
          })),

        closeTabInstance: (groupId, tabId) =>
          set((s) => {
            const tab = s.tabs.find((t) => t.id === tabId)
            if (!tab) return {}
            const ws = tab.workspaceId
            const layout = s.layout[ws]
            if (!layout) return {}
            const nextLayout = removeTabFromGroup(layout, groupId, tabId)
            const focused = s.activeGroupId[ws]
            const focusStillThere = focused && findGroup(nextLayout, focused)
            const base = {
              layout: { ...s.layout, [ws]: nextLayout },
              activeGroupId: {
                ...s.activeGroupId,
                [ws]: focusStillThere ? focused : firstGroup(nextLayout).id,
              },
            }
            // Keep the tab and its Y.Doc alive while another pane still shows it.
            if (allGroups(nextLayout).some((g) => g.tabIds.includes(tabId))) return base
            s.abortControllers[tabId]?.abort()
            const { [tabId]: _r, ...nextRuns } = s.resultRuns
            const { [tabId]: _rt, ...nextRunning } = s.runningTabs
            const { [tabId]: _ac, ...nextControllers } = s.abortControllers
            const { [tabId]: _pc, ...nextPending } = s.pendingConfirmations
            const { [tabId]: _sr, ...nextSelected } = s.selectedRunId
            return {
              ...base,
              tabs: s.tabs.filter((t) => t.id !== tabId),
              resultRuns: nextRuns,
              runningTabs: nextRunning,
              abortControllers: nextControllers,
              pendingConfirmations: nextPending,
              selectedRunId: nextSelected,
            }
          }),

        setActiveTab: (groupId, tabId) =>
          set((s) => {
            const tab = s.tabs.find((t) => t.id === tabId)
            if (!tab) return {}
            const ws = tab.workspaceId
            const layout = s.layout[ws]
            if (!layout || !findGroup(layout, groupId)) return {}
            return {
              layout: { ...s.layout, [ws]: setActiveInGroup(layout, groupId, tabId) },
              activeGroupId: { ...s.activeGroupId, [ws]: groupId },
            }
          }),

        moveTab: (fromGroupId, draggedTabId, toGroupId, targetTabId, position) =>
          set((s) => {
            const tab = s.tabs.find((t) => t.id === draggedTabId)
            if (!tab) return {}
            const ws = tab.workspaceId
            const layout = s.layout[ws]
            if (!layout) return {}
            const next = moveTabBetweenGroups(
              layout,
              fromGroupId,
              draggedTabId,
              toGroupId,
              targetTabId,
              position,
            )
            if (next === layout) return {}
            // The dragged tab is now active in the target group; focus it if it survived.
            const focusId = findGroup(next, toGroupId) ? toGroupId : firstGroup(next).id
            return {
              layout: { ...s.layout, [ws]: next },
              activeGroupId: { ...s.activeGroupId, [ws]: focusId },
            }
          }),

        focusGroup: (workspaceId, groupId) =>
          set((s) => ({ activeGroupId: { ...s.activeGroupId, [workspaceId]: groupId } })),

        splitActiveTab: (workspaceId, groupId, tabId, direction) =>
          set((s) => {
            const layout = s.layout[workspaceId]
            if (!layout) return {}
            const { node, newGroupId: gid } = splitGroup(
              layout,
              groupId,
              tabId,
              direction,
              newGroupId(),
            )
            if (node === layout) return {}
            // Focus the newly created pane (the tab now lives in both groups) and
            // give its editor keyboard focus once it mounts.
            return {
              layout: { ...s.layout, [workspaceId]: node },
              activeGroupId: { ...s.activeGroupId, [workspaceId]: gid },
              focusEditorRequest: `${gid}:${tabId}`,
            }
          }),

        splitTabToEdge: (workspaceId, tabId, side) =>
          set((s) => {
            const layout = s.layout[workspaceId]
            if (!layout) return {}
            const { node, newGroupId: gid } = splitToEdge(layout, tabId, side, newGroupId())
            if (node === layout) return {}
            return {
              layout: { ...s.layout, [workspaceId]: node },
              activeGroupId: { ...s.activeGroupId, [workspaceId]: gid },
              focusEditorRequest: `${gid}:${tabId}`,
            }
          }),

        setSplitSizes: (workspaceId, splitId, sizes) =>
          set((s) => {
            const layout = s.layout[workspaceId]
            if (!layout) return {}
            const apply = (n: LayoutNode): LayoutNode =>
              n.type === 'group'
                ? n
                : {
                    ...n,
                    sizes: n.id === splitId ? sizes : n.sizes,
                    children: n.children.map(apply),
                  }
            return { layout: { ...s.layout, [workspaceId]: apply(layout) } }
          }),

        setDraggingTab: (drag) => set({ draggingTab: drag }),

        setConnectionStatus: (connectionId, status) =>
          set((s) => {
            if (status === null) {
              const { [connectionId]: _drop, ...rest } = s.connectionStatus
              return { connectionStatus: rest }
            }
            return { connectionStatus: { ...s.connectionStatus, [connectionId]: status } }
          }),

        setNodeExpanded: (key, expanded) =>
          set((s) => ({ expandedNodes: { ...s.expandedNodes, [key]: expanded } })),

        collapseAllNodes: () => set({ expandedNodes: {} }),

        setFocusEditorRequest: (key) => set({ focusEditorRequest: key }),
        setPendingJump: (jump) => set({ pendingJump: jump }),
        clearPendingJump: () => set({ pendingJump: null }),

        updateTabContent: (tabId, content, ySnapshot?) =>
          set((s) => ({
            tabs: s.tabs.map((t) =>
              t.id === tabId
                ? {
                    ...t,
                    content,
                    ...(ySnapshot !== undefined ? { ySnapshot } : {}),
                    isDirty: t.etag !== undefined && content !== t.content ? true : t.isDirty,
                  }
                : t,
            ),
          })),

        updateTabEtag: (tabId, etag) =>
          set((s) => ({
            tabs: s.tabs.map((t) => (t.id === tabId ? { ...t, etag, isDirty: false } : t)),
          })),

        setTabConnection: (tabId, connectionId, driver?) =>
          set((s) => ({
            tabs: s.tabs.map((t) =>
              t.id === tabId ? { ...t, connectionId, ...(driver ? { driver } : {}) } : t,
            ),
          })),

        setMaximizedPane: (pane) => set({ maximizedPane: pane }),
        setActiveActivity: (activityId) => set({ activeActivityId: activityId }),
        setSidebarCollapsed: (collapsed) => set({ sidebarCollapsed: collapsed }),
        setActiveBottomPanel: (panelId) => set({ activeBottomPanelId: panelId }),
        setActivityBarExpanded: (expanded) => set({ activityBarExpanded: expanded }),
        setSelectedConnectionId: (workspaceId, connectionId) =>
          set((s) => ({
            selectedConnectionId: { ...s.selectedConnectionId, [workspaceId]: connectionId },
          })),

        setSession: (connectionId, sessionId) =>
          set((s) => ({ sessions: { ...s.sessions, [connectionId]: sessionId } })),

        clearSession: (connectionId) =>
          set((s) => {
            const { [connectionId]: _removed, ...rest } = s.sessions
            return { sessions: rest }
          }),

        disconnectSession: (connectionId) =>
          set((s) => {
            const { [connectionId]: _removed, ...rest } = s.sessions
            return {
              sessions: rest,
              expandedNodes: { ...s.expandedNodes, [connectionNodeKey(connectionId)]: false },
              lastDisconnect: { connectionId },
            }
          }),

        setTransactionState: (connectionId, state) =>
          set((s) => ({
            transactions: { ...s.transactions, [connectionId]: state },
            ...stoppedResultsPatch(s, state.stoppedCursors),
          })),

        clearTransactionState: (connectionId) =>
          set((s) => {
            const { [connectionId]: _removed, ...rest } = s.transactions
            return { transactions: rest }
          }),

        syncSessions: (backendSessions, scopeConnectionIds) =>
          set((s) => {
            if (!scopeConnectionIds) return { sessions: backendSessions }
            const next = { ...s.sessions }
            for (const id of scopeConnectionIds) delete next[id]
            for (const [id, sessionId] of Object.entries(backendSessions)) {
              next[Number(id)] = sessionId
            }
            return { sessions: next }
          }),

        beginRun: (tabId, sqls, connectionId) => {
          const runId = `run-${Date.now().toString(36)}-${(_runSeq++).toString(36)}`
          set((s) => ({
            resultRuns: {
              ...s.resultRuns,
              [tabId]: [
                ...(s.resultRuns[tabId] ?? []),
                {
                  id: runId,
                  tabId,
                  results: sqls.map((sql) => ({ status: 'pending' as const, sql })),
                  selectedIndex: 0,
                  createdAt: Date.now(),
                  connectionId,
                },
              ],
            },
            selectedRunId: { ...s.selectedRunId, [tabId]: runId },
            sharedSelectedRunId: runId,
            connectionSelectedRunId:
              connectionId !== undefined
                ? { ...s.connectionSelectedRunId, [connectionId]: runId }
                : s.connectionSelectedRunId,
          }))
          return runId
        },

        evictRuns: (tabId, runIds) =>
          set((s) => {
            const runs = s.resultRuns[tabId]
            if (!runs) return {}
            const evict = new Set(runIds)
            return {
              resultRuns: { ...s.resultRuns, [tabId]: runs.filter((r) => !evict.has(r.id)) },
            }
          }),

        setRunStatementResult: (tabId, runId, index, result) =>
          set((s) => {
            const runs = s.resultRuns[tabId]
            if (!runs) return {}
            return {
              resultRuns: {
                ...s.resultRuns,
                [tabId]: runs.map((run) => {
                  if (run.id !== runId) return run
                  const results = [...run.results]
                  results[index] = result
                  return { ...run, results }
                }),
              },
            }
          }),

        markRunRemainingSkipped: (tabId, runId, fromIndex) =>
          set((s) => {
            const runs = s.resultRuns[tabId]
            if (!runs) return {}
            return {
              resultRuns: {
                ...s.resultRuns,
                [tabId]: runs.map((run) =>
                  run.id === runId
                    ? { ...run, results: skipFromIndex(run.results, fromIndex) }
                    : run,
                ),
              },
            }
          }),

        setTabRunning: (tabId, running) =>
          set((s) => ({ runningTabs: { ...s.runningTabs, [tabId]: running } })),

        setTabController: (tabId, controller) =>
          set((s) => {
            if (controller === null) {
              const { [tabId]: _ac, ...rest } = s.abortControllers
              return { abortControllers: rest }
            }
            return { abortControllers: { ...s.abortControllers, [tabId]: controller } }
          }),

        setPendingConfirmation: (tabId, pending) =>
          set((s) => ({
            pendingConfirmations: { ...s.pendingConfirmations, [tabId]: pending },
          })),

        clearPendingConfirmation: (tabId) =>
          set((s) => {
            const { [tabId]: _pc, ...rest } = s.pendingConfirmations
            return { pendingConfirmations: rest }
          }),

        abandonPendingRunConfirmation: (tabId) =>
          set((s) => {
            const { [tabId]: pending, ...restPending } = s.pendingConfirmations
            const runs = s.resultRuns[tabId]
            if (!pending || !runs) return { pendingConfirmations: restPending }
            return {
              pendingConfirmations: restPending,
              resultRuns: {
                ...s.resultRuns,
                [tabId]: runs.map((run) =>
                  run.id === pending.runId
                    ? { ...run, results: skipFromIndex(run.results, pending.statementIndex) }
                    : run,
                ),
              },
            }
          }),

        setSelectedRun: (tabId, runId) =>
          set((s) => ({ selectedRunId: { ...s.selectedRunId, [tabId]: runId } })),

        setSharedSelectedRun: (runId) => set({ sharedSelectedRunId: runId }),

        setConnectionSelectedRun: (connectionId, runId) =>
          set((s) => ({
            connectionSelectedRunId: { ...s.connectionSelectedRunId, [connectionId]: runId },
          })),

        setResultsPanelMode: (mode) => set({ resultsPanelMode: mode }),

        setSelectedIndexInRun: (tabId, runId, index) =>
          set((s) => {
            const runs = s.resultRuns[tabId]
            if (!runs) return {}
            return {
              resultRuns: {
                ...s.resultRuns,
                [tabId]: runs.map((run) =>
                  run.id === runId ? { ...run, selectedIndex: index } : run,
                ),
              },
            }
          }),

        closeRunTab: (tabId, runId) =>
          set((s) => {
            const runs = s.resultRuns[tabId]
            if (!runs) return {}
            const closedIndex = runs.findIndex((r) => r.id === runId)
            const nextRuns = runs.filter((r) => r.id !== runId)
            const patch: Partial<IdeState> = {
              resultRuns: { ...s.resultRuns, [tabId]: nextRuns },
            }
            if (s.selectedRunId[tabId] === runId && nextRuns.length > 0) {
              const fallback = nextRuns[Math.max(0, closedIndex - 1)]
              patch.selectedRunId = { ...s.selectedRunId, [tabId]: fallback.id }
            }
            return patch
          }),

        toggleRunPin: (tabId, runId) =>
          set((s) => {
            const runs = s.resultRuns[tabId]
            if (!runs) return {}
            return {
              resultRuns: {
                ...s.resultRuns,
                [tabId]: runs.map((run) =>
                  run.id === runId ? { ...run, pinned: !run.pinned } : run,
                ),
              },
            }
          }),

        openConsole: (workspace, yState, connectionId, driver, title) =>
          set((s) => {
            const wsConsoleTabs = s.tabs.filter(
              (t) => t.workspaceId === workspace.id && t.kind === 'scratch',
            )
            const maxNum = wsConsoleTabs.reduce((max, t) => {
              const m = t.id.match(/^scratch:\d+:(\d+)$/)
              return m ? Math.max(max, parseInt(m[1], 10)) : max
            }, 0)
            const num = maxNum + 1
            const tab: EditorTab = {
              id: `scratch:${workspace.id}:${num}`,
              workspaceId: workspace.id,
              title: title
                ? dedupeConsoleTitle(
                    title,
                    wsConsoleTabs.map((t) => t.title),
                  )
                : `Console ${num}`,
              kind: 'scratch',
              content: DEFAULT_CONSOLE_CONTENT,
              yState,
              ...(connectionId !== undefined ? { connectionId } : {}),
              ...(driver ? { driver } : {}),
            }
            const exists = s.tabs.some((t) => t.id === tab.id)
            const { layout, groupId } = ensureWorkspaceLayout(s, workspace.id)
            return {
              tabs: exists ? s.tabs : [...s.tabs, tab],
              layout: {
                ...s.layout,
                [workspace.id]: setActive(addTab(layout, groupId, tab.id), tab.id),
              },
              activeGroupId: { ...s.activeGroupId, [workspace.id]: groupId },
            }
          }),
      }),
      {
        name: storageKey,
        version: 1,
        // Migrate v0 state (flat `activeTabIds`) to the v1 layout tree: one group
        // per workspace built from its tabs + the old active tab. Zero data loss.
        migrate: (persisted, version) => {
          const state = persisted as
            (IdeState & { activeTabIds?: Record<number, string> }) | undefined
          if (!state) return persisted as IdeState
          if (version >= 1 && state.layout) return state as IdeState
          const byWs: Record<number, string[]> = {}
          for (const tab of state.tabs ?? []) (byWs[tab.workspaceId] ??= []).push(tab.id)
          const layout: Record<number, LayoutNode> = {}
          const activeGroupId: Record<number, string> = {}
          for (const [wsStr, ids] of Object.entries(byWs)) {
            const ws = Number(wsStr)
            const gid = `grp-mig-${ws}`
            layout[ws] = migrateToLayout(gid, ids, state.activeTabIds?.[ws])
            activeGroupId[ws] = gid
          }
          const { activeTabIds: _drop, ...rest } = state
          return { ...rest, layout, activeGroupId } as IdeState
        },
        storage: createJSONStorage(() =>
          role === 'ephemeral'
            ? { getItem: async () => null, setItem: async () => {}, removeItem: async () => {} }
            : makeRoleGatedStorage(storageKey, canPersist),
        ),
        // Exclude ephemeral query results from IndexedDB — they can be large
        // and are meaningless after a page reload anyway.
        partialize: ({
          resultRuns: _r,
          runningTabs: _rt,
          abortControllers: _ac,
          pendingConfirmations: _pc,
          selectedRunId: _sr,
          sharedSelectedRunId: _ssr,
          connectionSelectedRunId: _csr,
          draggingTab: _dt,
          focusEditorRequest: _fe,
          pendingJump: _pj,
          connectionStatus: _cs,
          transactions: _t,
          diagramLoadRequested: _dlr,
          lastDisconnect: _ld,
          ...state
        }) => state,
      },
    ),
  )

  // Compete for the primary lock; the holder is the only window that persists.
  const cleanupElection =
    role === 'ephemeral'
      ? () => {}
      : electPrimary(`sqlwarden-ide-primary:${orgSlug}:${accountId}`, () => {
          isPrimary = true
        })
  ;(store as unknown as { __cleanupElection?: () => void }).__cleanupElection = cleanupElection

  return store
}

// ─── React context + hook ──────────────────────────────────────────────────────

export type IdeStore = ReturnType<typeof createIdeStore>

export const IdeStoreContext = createContext<IdeStore | null>(null)

// No-op fallback used when useIde is called without a provider. This happens
// during React's dev-mode error-recovery replay render, which invokes render
// functions against the committed tree (where the provider may not exist yet)
// to generate an accurate stack trace. Using a fallback means the replay
// renders harmlessly with empty state instead of crashing, allowing the real
// error boundary to show a useful UI.
const _noop = () => {}
const _contextFallback = createStore<IdeState & IdeActions>()(() => ({
  activeWorkspaceId: undefined,
  maximizedPane: null,
  activeActivityId: 'connections',
  sidebarCollapsed: false,
  activeBottomPanelId: 'results',
  activityBarExpanded: false,
  layout: {},
  activeGroupId: {},
  selectedConnectionId: {},
  draggingTab: null,
  focusEditorRequest: null,
  pendingJump: null,
  connectionStatus: {},
  expandedNodes: {},
  tabs: [],
  sessions: {},
  lastDisconnect: null,
  resultRuns: {},
  selectedRunId: {},
  sharedSelectedRunId: undefined,
  connectionSelectedRunId: {},
  resultsPanelMode: 'shared',
  runningTabs: {},
  abortControllers: {},
  pendingConfirmations: {},
  transactions: {},
  diagramLoadRequested: {},
  setActiveWorkspace: _noop,
  openTab: _noop,
  openTabToSide: _noop,
  ensureTab: _noop,
  requestDiagramLoad: _noop,
  closeTab: _noop,
  renameTabByFileId: _noop,
  closeTabInstance: _noop,
  setActiveTab: _noop,
  moveTab: _noop,
  focusGroup: _noop,
  splitActiveTab: _noop,
  splitTabToEdge: _noop,
  setSplitSizes: _noop,
  setDraggingTab: _noop,
  setFocusEditorRequest: _noop,
  setPendingJump: _noop,
  clearPendingJump: _noop,
  setConnectionStatus: _noop,
  setNodeExpanded: _noop,
  collapseAllNodes: _noop,
  updateTabContent: _noop,
  updateTabEtag: _noop,
  setTabConnection: _noop,
  setMaximizedPane: _noop,
  setActiveActivity: _noop,
  setSidebarCollapsed: _noop,
  setActiveBottomPanel: _noop,
  setActivityBarExpanded: _noop,
  setSelectedConnectionId: _noop,
  setSession: _noop,
  clearSession: _noop,
  disconnectSession: _noop,
  syncSessions: _noop,
  beginRun: () => '',
  evictRuns: _noop,
  setRunStatementResult: _noop,
  markRunRemainingSkipped: _noop,
  setTabRunning: _noop,
  setTabController: _noop,
  setPendingConfirmation: _noop,
  clearPendingConfirmation: _noop,
  abandonPendingRunConfirmation: _noop,
  setSelectedRun: _noop,
  setSharedSelectedRun: _noop,
  setConnectionSelectedRun: _noop,
  setResultsPanelMode: _noop,
  setSelectedIndexInRun: _noop,
  closeRunTab: _noop,
  toggleRunPin: _noop,
  openConsole: _noop,
  setTransactionState: _noop,
  clearTransactionState: _noop,
}))

export function useIde<T>(selector: (state: IdeState & IdeActions) => T): T {
  const store = useContext(IdeStoreContext) ?? _contextFallback
  return useStore(store, selector)
}

/**
 * The store instance itself, for reading the freshest state inside async
 * callbacks. A value captured through useIde is the value of the render the
 * callback was created in, which goes stale as soon as the callback awaits a
 * mutation that updates the store.
 */
export function useIdeStoreApi(): IdeStore {
  return useContext(IdeStoreContext) ?? (_contextFallback as unknown as IdeStore)
}

// ─── Tab factory functions ──────────────────────────────────────────────────────

export const DEFAULT_CONSOLE_CONTENT = ''

export function newConnectionTab(connection: Connection, workspace: Workspace): EditorTab {
  return {
    id: `connection:${connection.id}`,
    workspaceId: workspace.id,
    title: connection.name,
    kind: 'connection',
    subtitle: connection.driver,
    connectionId: connection.id,
    driver: connection.driver,
    content: `-- ${connection.name}\nSELECT 1;`,
  }
}

export function newFileTab(file: WorkspaceFile, workspace: Workspace): EditorTab {
  return {
    id: `file:${file.id}`,
    workspaceId: workspace.id,
    title: file.name,
    kind: 'file',
    subtitle: file.name,
    fileId: file.id,
    fileMediaType: file.media_type,
    fileKind: file.file_kind,
    fileSizeBytes: file.size_bytes,
    content: '',
  }
}
