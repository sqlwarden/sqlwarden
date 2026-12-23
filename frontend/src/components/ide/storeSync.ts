import { closesInEveryWindow, transactionsLosingLastTab } from './openTransactions'
import { cancelDiscardsChanges } from './runningBatches'
import type { EditorTab, IdeActions, IdeState, TransactionState } from './useIdeStore'

type StoreSyncState = Pick<
  IdeState,
  'abortControllers' | 'lastDisconnect' | 'resultRuns' | 'sessions' | 'tabs' | 'transactions'
> &
  Pick<
    IdeActions,
    | 'clearSession'
    | 'clearTransactionState'
    | 'closeTab'
    | 'disconnectSession'
    | 'ensureTab'
    | 'setSession'
    | 'setTransactionState'
    | 'updateTabEtag'
  >

export type StoreSyncStore = {
  getState: () => StoreSyncState
  subscribe: (listener: (state: StoreSyncState) => void) => () => void
}

export type StoreSyncChannel = {
  addEventListener: (type: 'message', listener: (event: MessageEvent) => void) => void
  removeEventListener: (type: 'message', listener: (event: MessageEvent) => void) => void
  postMessage: (message: unknown) => void
  close: () => void
}

/** Synchronizes shared editor tabs, etags, database sessions, and their
 *  transaction state between windows. */
export function createStoreSync(store: StoreSyncStore, channel: StoreSyncChannel) {
  const previousEtags = new Map<string, string>()
  const previousTabs = new Map<string, number | undefined>()
  let previousSessions: Record<number, string> = {}
  let previousTransactions: Record<number, TransactionState> = {}
  let previousDisconnect: IdeState['lastDisconnect'] = null
  let applyingRemote = false
  let seeded = false

  /** The window that closed the tab asked about an open transaction, but only
   *  for the connection the tab has there. A tab that this window moved to
   *  another connection stays when it is the last way to that transaction. So
   *  does a tab whose query, which only this window knows, cannot be cancelled
   *  without losing changes. */
  function closeRemotely(tabId: string, remoteConnectionId: unknown) {
    const state = store.getState()
    const tab = state.tabs.find((candidate) => candidate.id === tabId)
    if (
      tab?.connectionId !== remoteConnectionId &&
      transactionsLosingLastTab(state, new Set([tabId]), []).length > 0
    ) {
      return
    }
    if (cancelDiscardsChanges(state, tabId)) return
    state.closeTab(tabId)
  }

  function handleRemote(event: MessageEvent) {
    const message = event.data as Record<string, unknown>
    if (!message?.type) return

    applyingRemote = true
    try {
      if (
        message.type === 'etag-update' &&
        typeof message.tabId === 'string' &&
        typeof message.etag === 'string'
      ) {
        store.getState().updateTabEtag(message.tabId, message.etag)
      } else if (message.type === 'tab-opened' && message.tab) {
        store.getState().ensureTab(message.tab as EditorTab)
      } else if (message.type === 'tab-closed' && typeof message.tabId === 'string') {
        closeRemotely(message.tabId, message.connectionId)
      } else if (
        message.type === 'session-set' &&
        typeof message.connectionId === 'number' &&
        typeof message.sessionId === 'string'
      ) {
        store.getState().setSession(message.connectionId, message.sessionId)
      } else if (message.type === 'session-cleared' && typeof message.connectionId === 'number') {
        store.getState().clearSession(message.connectionId)
      } else if (
        message.type === 'session-disconnected' &&
        typeof message.connectionId === 'number'
      ) {
        store.getState().disconnectSession(message.connectionId)
      } else if (
        message.type === 'transaction-set' &&
        typeof message.connectionId === 'number' &&
        message.state
      ) {
        store
          .getState()
          .setTransactionState(message.connectionId, message.state as TransactionState)
      } else if (
        message.type === 'transaction-cleared' &&
        typeof message.connectionId === 'number'
      ) {
        store.getState().clearTransactionState(message.connectionId)
      }
    } finally {
      applyingRemote = false
    }
  }

  const unsubscribe = store.subscribe((state) => {
    const currentTabIds = new Set(state.tabs.map((tab) => tab.id))

    // Persist hydration is the first store notification. Seed the comparison
    // snapshot without treating restored data as newly-created state.
    if (!seeded) {
      seeded = true
      for (const tab of state.tabs) {
        previousTabs.set(tab.id, tab.connectionId)
        if (tab.etag !== undefined) previousEtags.set(tab.id, tab.etag)
      }
      previousSessions = { ...state.sessions }
      previousTransactions = state.transactions
      previousDisconnect = state.lastDisconnect
      return
    }

    if (!applyingRemote) {
      for (const tab of state.tabs) {
        const previous = previousEtags.get(tab.id)
        if (tab.etag !== undefined && tab.etag !== previous) {
          channel.postMessage({ type: 'etag-update', tabId: tab.id, etag: tab.etag })
        }
      }
      for (const tab of state.tabs) {
        if (!previousTabs.has(tab.id) && tab.kind === 'scratch') {
          channel.postMessage({ type: 'tab-opened', tab })
        }
      }
      for (const [id, connectionId] of previousTabs) {
        if (!currentTabIds.has(id) && closesInEveryWindow(id)) {
          channel.postMessage({ type: 'tab-closed', tabId: id, connectionId })
        }
      }
      for (const [connectionIdText, sessionId] of Object.entries(state.sessions)) {
        const connectionId = Number(connectionIdText)
        if (previousSessions[connectionId] !== sessionId) {
          channel.postMessage({ type: 'session-set', connectionId, sessionId })
        }
      }
      for (const connectionIdText of Object.keys(previousSessions)) {
        const connectionId = Number(connectionIdText)
        if (!(connectionId in state.sessions)) {
          channel.postMessage({ type: 'session-cleared', connectionId })
        }
      }
      if (state.lastDisconnect && state.lastDisconnect !== previousDisconnect) {
        channel.postMessage({
          type: 'session-disconnected',
          connectionId: state.lastDisconnect.connectionId,
        })
      }
      for (const [id, transaction] of Object.entries(state.transactions)) {
        const connectionId = Number(id)
        if (previousTransactions[connectionId] !== transaction) {
          channel.postMessage({ type: 'transaction-set', connectionId, state: transaction })
        }
      }
      for (const id of Object.keys(previousTransactions)) {
        const connectionId = Number(id)
        if (!(connectionId in state.transactions)) {
          channel.postMessage({ type: 'transaction-cleared', connectionId })
        }
      }
    }

    previousTabs.clear()
    previousEtags.clear()
    for (const tab of state.tabs) {
      previousTabs.set(tab.id, tab.connectionId)
      if (tab.etag !== undefined) previousEtags.set(tab.id, tab.etag)
    }
    previousSessions = { ...state.sessions }
    previousTransactions = state.transactions
    previousDisconnect = state.lastDisconnect
  })

  channel.addEventListener('message', handleRemote)
  return () => {
    unsubscribe()
    channel.removeEventListener('message', handleRemote)
    channel.close()
  }
}
