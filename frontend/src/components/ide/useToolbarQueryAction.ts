import { useQuery } from '@tanstack/react-query'
import { useCallback, useEffect, useState } from 'react'
import { toast } from 'sonner'
import { engineDetailQueryOptions } from '#/lib/api/queries/database'
import type { Connection, Workspace } from '#/lib/api/types'
import { backendEngineId } from './engines/registry'
import { sqlStatementAtCursor } from './sqlStatements'
import type { EditorTab } from './useIdeStore'
import { useIde } from './useIdeStore'
import { useConnectionActions } from './useConnectionActions'
import { useEditorViewRegistry, type EditorViewRegistry } from './useEditorViewRegistry'
import { useQueryExecution } from './useQueryExecution'
import { useRunAllStatements } from './useRunAllStatements'
import { useQueryRunRegistry, type TabQueryRunner } from './useQueryRunRegistry'
import { useYDocRegistry, type YDocRegistry } from './useYDocRegistry'

export function resolveEditorSql({
  activeGroupId,
  tab,
  viewRegistry,
  documentRegistry,
}: {
  activeGroupId?: string
  tab?: EditorTab
  viewRegistry: EditorViewRegistry
  documentRegistry: YDocRegistry
}): string {
  if (!tab) return ''
  const view = viewRegistry.get(activeGroupId ? `${activeGroupId}:${tab.id}` : tab.id)
  if (view) {
    const selection = view.state.selection.main
    if (selection.from !== selection.to)
      return view.state.sliceDoc(selection.from, selection.to).trim()
    return sqlStatementAtCursor(view.state.doc.toString(), selection.head)
  }
  const document = documentRegistry.get(tab.id)
  return (document ? document.getText('content').toString() : tab.content).trim()
}

export function resolveEditorDocumentText({
  activeGroupId,
  tab,
  viewRegistry,
  documentRegistry,
}: {
  activeGroupId?: string
  tab?: EditorTab
  viewRegistry: EditorViewRegistry
  documentRegistry: YDocRegistry
}): string {
  if (!tab) return ''
  const view = viewRegistry.get(activeGroupId ? `${activeGroupId}:${tab.id}` : tab.id)
  if (view) return view.state.doc.toString().trim()
  const document = documentRegistry.get(tab.id)
  return (document ? document.getText('content').toString() : tab.content).trim()
}

export function useToolbarQueryAction({
  orgSlug,
  workspace,
  activeTab,
  activeGroupId,
  activeConnection,
  hasConnections,
  bindShortcut = true,
}: {
  orgSlug: string
  workspace: Workspace
  activeTab?: EditorTab
  activeGroupId?: string
  activeConnection?: Connection
  hasConnections: boolean
  /** Registers the Ctrl/Cmd+Enter run shortcut. A workspace has exactly one
   *  "global" active tab, so only one caller (the toolbar) should bind it —
   *  callers scoped to a single split pane (e.g. an editor context menu) pass
   *  false to avoid double-registering the listener. */
  bindShortcut?: boolean
}) {
  const documentRegistry = useYDocRegistry()
  const viewRegistry = useEditorViewRegistry()
  const maximizedPane = useIde((state) => state.maximizedPane)
  const setMaximizedPane = useIde((state) => state.setMaximizedPane)
  const activeBottomPanelId = useIde((state) => state.activeBottomPanelId)
  const setActiveBottomPanel = useIde((state) => state.setActiveBottomPanel)
  const { connect, sessions } = useConnectionActions(orgSlug, workspace)

  // Running a query should surface its output, switching focus to Results
  // even if another bottom tab (History/Favorites) currently has focus.
  const ensureResultsVisible = useCallback(() => {
    if (maximizedPane === 'editor') setMaximizedPane(null)
    if (activeBottomPanelId !== 'results') setActiveBottomPanel('results')
  }, [maximizedPane, setMaximizedPane, activeBottomPanelId, setActiveBottomPanel])

  const needsConnect = useCallback(
    (connection: Connection) => {
      if (sessions[connection.id]) return false
      toast.warning(`Not connected to ${connection.name}.`, {
        action: {
          label: 'Connect',
          onClick: () => connect(connection, { openConsole: false }),
        },
      })
      return true
    },
    [connect, sessions],
  )
  const {
    cancel: cancelRun,
    confirmAt: confirmAtPlain,
    isRunning: isRunningPlain,
    run: execute,
  } = useQueryExecution(orgSlug, workspace.id, activeTab?.id, activeConnection?.id)
  const {
    runAll: executeAll,
    confirmAt: confirmAtBatch,
    cancel: cancelBatch,
    isRunning: isRunningBatch,
  } = useRunAllStatements(orgSlug, workspace.id, activeTab?.id, activeConnection?.id)

  const isRunning = isRunningPlain || isRunningBatch

  const cancel = useCallback(() => {
    cancelRun()
    cancelBatch()
  }, [cancelRun, cancelBatch])

  const resolveSql = useCallback(
    () =>
      resolveEditorSql({
        activeGroupId,
        tab: activeTab,
        viewRegistry,
        documentRegistry,
      }),
    [activeGroupId, activeTab, viewRegistry, documentRegistry],
  )

  const resolveDocumentText = useCallback(
    () =>
      resolveEditorDocumentText({
        activeGroupId,
        tab: activeTab,
        viewRegistry,
        documentRegistry,
      }),
    [activeGroupId, activeTab, viewRegistry, documentRegistry],
  )

  const run = useCallback(
    async (sqlOverride?: string) => {
      if (!activeTab || isRunning) return
      if (!activeConnection) {
        toast.warning(
          hasConnections
            ? 'Select a connection to run this query.'
            : 'No connection available. Add a connection to run queries.',
        )
        return
      }
      if (needsConnect(activeConnection)) return
      const sql = sqlOverride ?? resolveSql()
      if (!sql) return
      ensureResultsVisible()
      await execute(sql)
    },
    [
      activeTab,
      activeConnection,
      hasConnections,
      isRunning,
      ensureResultsVisible,
      needsConnect,
      resolveSql,
      execute,
    ],
  )

  const runOnConnection = useCallback<TabQueryRunner>(
    async (connection, sql) => {
      if (!activeTab || isRunning) return
      if (needsConnect(connection)) return
      if (!sql) return
      ensureResultsVisible()
      await execute(sql, undefined, connection.id)
    },
    [activeTab, isRunning, ensureResultsVisible, needsConnect, execute],
  )

  const queryRunRegistry = useQueryRunRegistry()
  const activeTabId = activeTab?.id
  useEffect(() => {
    if (!bindShortcut || !activeTabId) return
    const tabId = activeTabId
    queryRunRegistry.register(tabId, runOnConnection)
    return () => queryRunRegistry.unregister(tabId, runOnConnection)
  }, [bindShortcut, activeTabId, queryRunRegistry, runOnConnection])

  const { data: activeEngine } = useQuery({
    ...engineDetailQueryOptions(backendEngineId(activeConnection?.driver ?? '')),
    enabled: !!activeConnection,
  })
  const canExplain = Boolean(activeConnection && activeEngine?.explain)
  const canExplainAnalyze = Boolean(activeConnection && activeEngine?.explain?.supports_analyze)

  const explain = useCallback(
    async (analyze: boolean, sqlOverride?: string) => {
      if (!activeTab || isRunning) return
      if (!activeConnection) {
        toast.warning(
          hasConnections
            ? 'Select a connection to run this query.'
            : 'No connection available. Add a connection to run queries.',
        )
        return
      }
      if (needsConnect(activeConnection)) return
      const sql = sqlOverride ?? resolveSql()
      if (!sql) return
      if (analyze && !canExplainAnalyze) {
        toast.warning('This connection does not support EXPLAIN ANALYZE.')
        return
      }
      ensureResultsVisible()
      // The backend wraps `sql` in its EXPLAIN form and validates it is a
      // single statement — see POST .../query's `explain` field.
      await execute(sql, analyze ? 'analyze' : 'plain')
    },
    [
      activeTab,
      activeConnection,
      canExplainAnalyze,
      hasConnections,
      isRunning,
      ensureResultsVisible,
      needsConnect,
      resolveSql,
      execute,
    ],
  )

  const [explainAnalyzeConfirmSql, setExplainAnalyzeConfirmSql] = useState<string | null>(null)

  const handleExplainClick = useCallback(() => {
    void explain(false)
  }, [explain])

  const handleExplainAnalyzeClick = useCallback(() => {
    const sql = resolveSql()
    if (!sql) return
    setExplainAnalyzeConfirmSql(sql)
  }, [resolveSql])

  const closeExplainAnalyzeConfirm = useCallback(() => setExplainAnalyzeConfirmSql(null), [])

  const confirmExplainAnalyze = useCallback(() => {
    const sql = explainAnalyzeConfirmSql
    setExplainAnalyzeConfirmSql(null)
    if (sql) void explain(true, sql)
  }, [explainAnalyzeConfirmSql, explain])

  const confirmAt = useCallback(
    async (index: number) => {
      await Promise.all([confirmAtPlain(index), confirmAtBatch(index)])
    },
    [confirmAtPlain, confirmAtBatch],
  )

  const runAll = useCallback(
    async (sqls: string[]) => {
      if (!activeTab || isRunning || sqls.length === 0) return
      if (!activeConnection) {
        toast.warning(
          hasConnections
            ? 'Select a connection to run this query.'
            : 'No connection available. Add a connection to run queries.',
        )
        return
      }
      if (needsConnect(activeConnection)) return
      ensureResultsVisible()
      await executeAll(sqls)
    },
    [
      activeTab,
      activeConnection,
      executeAll,
      hasConnections,
      isRunning,
      ensureResultsVisible,
      needsConnect,
    ],
  )

  useEffect(() => {
    if (!bindShortcut) return
    function onKeyDown(event: KeyboardEvent) {
      if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
        event.preventDefault()
        event.stopPropagation()
        void run()
      }
    }
    window.addEventListener('keydown', onKeyDown, { capture: true })
    return () => window.removeEventListener('keydown', onKeyDown, { capture: true })
  }, [run, bindShortcut])

  return {
    cancel,
    canExplain,
    canExplainAnalyze,
    closeExplainAnalyzeConfirm,
    confirmAt,
    confirmExplainAnalyze,
    explain,
    explainAnalyzeConfirmSql,
    handleExplainAnalyzeClick,
    handleExplainClick,
    isRunning,
    resolveDocumentText,
    resolveSql,
    run,
    runAll,
  }
}
