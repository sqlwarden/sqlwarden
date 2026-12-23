import type { PropsWithChildren } from 'react'
import { act, renderHook } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { createIdeStore, IdeStoreContext } from './useIdeStore'
import { useOpenTransactionWarning } from './useUnloadWarning'

/** Whether the browser would ask before it leaves the page. */
function asksBeforeUnload(): boolean {
  return !window.dispatchEvent(new Event('beforeunload', { cancelable: true }))
}

describe('useOpenTransactionWarning', () => {
  it('warns only while a transaction is open on a database session', () => {
    const store = createIdeStore('acme', 1, 'ephemeral')
    function wrapper({ children }: PropsWithChildren) {
      return <IdeStoreContext.Provider value={store}>{children}</IdeStoreContext.Provider>
    }
    const setOpen = (open: boolean) =>
      act(() => {
        store
          .getState()
          .setTransactionState(7, { mode: 'manual', open, pendingStatements: 0, statements: [] })
      })
    act(() => {
      store.getState().setSession(7, 'session-7')
    })
    const view = renderHook(() => useOpenTransactionWarning(), { wrapper })

    expect(asksBeforeUnload()).toBe(false)
    setOpen(false) // manual commit mode without a transaction
    expect(asksBeforeUnload()).toBe(false)
    setOpen(true)
    expect(asksBeforeUnload()).toBe(true)
    setOpen(false)
    expect(asksBeforeUnload()).toBe(false)

    setOpen(true)
    act(() => {
      store.getState().clearSession(7)
    })
    expect(asksBeforeUnload()).toBe(false)

    act(() => {
      store.getState().setSession(7, 'session-8')
    })
    expect(asksBeforeUnload()).toBe(true)
    view.unmount()
    expect(asksBeforeUnload()).toBe(false)
  })
})
