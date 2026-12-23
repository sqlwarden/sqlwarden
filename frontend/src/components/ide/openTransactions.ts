import type { WindowTab } from './otherWindows'
import type { IdeState } from './useIdeStore'

type TransactionView = Pick<IdeState, 'sessions' | 'transactions'>

/** The connections with a transaction that still has uncommitted work. State
 *  that outlived its database session does not count. */
export function openTransactionConnections(state: TransactionView): number[] {
  return Object.entries(state.transactions)
    .filter(([id, transaction]) => transaction.open && Boolean(state.sessions[Number(id)]))
    .map(([id]) => Number(id))
}

/** A console closes in every window at once; other tabs only where the user
 *  closes them. See storeSync. */
export function closesInEveryWindow(tabId: string): boolean {
  return tabId.startsWith('scratch:')
}

/** The connections with an open transaction whose last editor tab, in any pane
 *  or window, is among the tabs that are about to leave it, by closing or by
 *  switching to another connection. `otherWindowTabs` are the tabs that stay
 *  open in other windows. */
export function transactionsLosingLastTab(
  state: TransactionView & Pick<IdeState, 'tabs'>,
  leaving: ReadonlySet<string>,
  otherWindowTabs: WindowTab[],
): number[] {
  const affected = new Set(
    state.tabs.filter((tab) => leaving.has(tab.id)).map((tab) => tab.connectionId),
  )
  const remaining = new Set([
    ...state.tabs.filter((tab) => !leaving.has(tab.id)).map((tab) => tab.connectionId),
    ...otherWindowTabs.map((tab) => tab.connectionId),
  ])
  return openTransactionConnections(state).filter((id) => affected.has(id) && !remaining.has(id))
}
