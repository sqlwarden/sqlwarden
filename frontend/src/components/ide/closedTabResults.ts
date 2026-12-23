import { closesInEveryWindow } from './openTransactions'
import type { WindowTab } from './otherWindows'
import { closeRunCursors } from './resultRunHistory'
import type { EditorTab, IdeStore, ResultRun } from './useIdeStore'

function hasOpenCursor(run: ResultRun): boolean {
  return run.results.some((result) => result.status === 'ok' && result.data.query_cursor_id)
}

/** Stops the half-read results of every tab that leaves the store, however it
 *  was closed. The results of a tab that is still open in another window are
 *  left alone. Returns a function that stops watching. */
export function stopClosedTabResults(
  store: IdeStore,
  orgSlug: string,
  otherWindowTabs: () => Promise<WindowTab[]>,
) {
  async function stop(tab: EditorTab, runs: ResultRun[]) {
    if (
      !closesInEveryWindow(tab.id) &&
      (await otherWindowTabs()).some((other) => other.id === tab.id)
    ) {
      return
    }
    for (const run of runs) {
      await closeRunCursors(orgSlug, tab.workspaceId, tab.connectionId, run)
    }
  }

  let previous = store.getState()
  return store.subscribe((state) => {
    const before = previous
    previous = state
    if (before.tabs === state.tabs) return
    const open = new Set(state.tabs.map((tab) => tab.id))
    for (const tab of before.tabs) {
      if (open.has(tab.id)) continue
      const runs = (before.resultRuns[tab.id] ?? []).filter(hasOpenCursor)
      if (runs.length > 0) void stop(tab, runs)
    }
  })
}
