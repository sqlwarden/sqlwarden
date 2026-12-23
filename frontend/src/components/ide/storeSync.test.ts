import { createStore } from 'zustand/vanilla'
import { describe, expect, it, vi } from 'vitest'
import { createStoreSync, type StoreSyncChannel, type StoreSyncStore } from './storeSync'
import type { EditorTab } from './useIdeStore'

type TestState = ReturnType<StoreSyncStore['getState']>

function testStore() {
  return createStore<TestState>((set) => ({
    tabs: [],
    sessions: {},
    transactions: {},
    setTransactionState: (connectionId, transaction) =>
      set((state) => ({
        ...state,
        transactions: { ...state.transactions, [connectionId]: transaction },
      })),
    clearTransactionState: (connectionId) =>
      set((state) => {
        const transactions = { ...state.transactions }
        delete transactions[connectionId]
        return { ...state, transactions }
      }),
    ensureTab: (tab) =>
      set((state) =>
        state.tabs.some((item) => item.id === tab.id)
          ? state
          : { ...state, tabs: [...state.tabs, tab] },
      ),
    closeTab: (tabId) =>
      set((state) => ({ ...state, tabs: state.tabs.filter((tab) => tab.id !== tabId) })),
    updateTabEtag: (tabId, etag) =>
      set((state) => ({
        ...state,
        tabs: state.tabs.map((tab) => (tab.id === tabId ? { ...tab, etag } : tab)),
      })),
    setSession: (connectionId, sessionId) =>
      set((state) => ({
        ...state,
        sessions: { ...state.sessions, [connectionId]: sessionId },
      })),
    clearSession: (connectionId) =>
      set((state) => {
        const sessions = { ...state.sessions }
        delete sessions[connectionId]
        return { ...state, sessions }
      }),
  }))
}

function testChannel() {
  let listener: ((event: MessageEvent) => void) | undefined
  const channel: StoreSyncChannel & { receive: (data: unknown) => void } = {
    addEventListener: vi.fn((_type, next) => {
      listener = next
    }),
    removeEventListener: vi.fn(),
    postMessage: vi.fn(),
    close: vi.fn(),
    receive: (data) => listener?.(new MessageEvent('message', { data })),
  }
  return channel
}

const scratch: EditorTab = {
  id: 'scratch:1:1',
  workspaceId: 1,
  title: 'Console 1',
  kind: 'scratch',
  content: '',
}

describe('createStoreSync', () => {
  it('seeds without broadcasting restored state, then broadcasts local changes', () => {
    const store = testStore()
    const channel = testChannel()
    createStoreSync(store, channel)

    store.setState((state) => ({ ...state }))
    expect(channel.postMessage).not.toHaveBeenCalled()

    store.getState().ensureTab(scratch)
    store.getState().setSession(7, 'session-7')
    expect(channel.postMessage).toHaveBeenCalledWith({ type: 'tab-opened', tab: scratch })
    expect(channel.postMessage).toHaveBeenCalledWith({
      type: 'session-set',
      connectionId: 7,
      sessionId: 'session-7',
    })
  })

  it('applies remote changes without echoing them', () => {
    const store = testStore()
    const channel = testChannel()
    createStoreSync(store, channel)
    store.setState((state) => ({ ...state }))

    channel.receive({ type: 'tab-opened', tab: scratch })
    channel.receive({ type: 'session-set', connectionId: 7, sessionId: 'remote' })

    expect(store.getState().tabs).toContainEqual(scratch)
    expect(store.getState().sessions[7]).toBe('remote')
    expect(channel.postMessage).not.toHaveBeenCalled()
  })

  it('shares transaction state, so that every window knows about an open transaction', () => {
    const store = testStore()
    const channel = testChannel()
    createStoreSync(store, channel)
    store.setState((state) => ({ ...state }))
    const open = { mode: 'manual' as const, open: true, pendingStatements: 1, statements: [] }

    store.getState().setTransactionState(7, open)
    expect(channel.postMessage).toHaveBeenLastCalledWith({
      type: 'transaction-set',
      connectionId: 7,
      state: open,
    })
    store.getState().clearTransactionState(7)
    expect(channel.postMessage).toHaveBeenLastCalledWith({
      type: 'transaction-cleared',
      connectionId: 7,
    })

    vi.mocked(channel.postMessage).mockClear()
    channel.receive({ type: 'transaction-set', connectionId: 8, state: open })
    expect(store.getState().transactions[8]).toEqual(open)
    channel.receive({ type: 'transaction-cleared', connectionId: 8 })
    expect(store.getState().transactions[8]).toBeUndefined()
    expect(channel.postMessage).not.toHaveBeenCalled()
  })

  it('closes a console with the other window, unless it is the last way to a transaction there', () => {
    const store = testStore()
    const channel = testChannel()
    createStoreSync(store, channel)
    const moved = { ...scratch, id: 'scratch:1:2', connectionId: 8 }
    store.setState((state) => ({
      ...state,
      tabs: [{ ...scratch, connectionId: 7 }, moved],
      sessions: { 7: 's7', 8: 's8' },
      transactions: {
        7: { mode: 'manual', open: true, pendingStatements: 1, statements: [] },
        8: { mode: 'manual', open: true, pendingStatements: 1, statements: [] },
      },
    }))

    // The other window asked about connection 7 before it closed both.
    channel.receive({ type: 'tab-closed', tabId: 'scratch:1:1', connectionId: 7 })
    channel.receive({ type: 'tab-closed', tabId: 'scratch:1:2', connectionId: 7 })

    expect(store.getState().tabs.map((tab) => tab.id)).toEqual(['scratch:1:2'])
  })

  it('stops listening and closes the channel during cleanup', () => {
    const store = testStore()
    const channel = testChannel()
    const cleanup = createStoreSync(store, channel)
    cleanup()
    expect(channel.removeEventListener).toHaveBeenCalledOnce()
    expect(channel.close).toHaveBeenCalledOnce()
  })
})
