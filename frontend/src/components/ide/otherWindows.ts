import { createContext, useContext } from 'react'
import type { StoreSyncChannel } from './storeSync'
import type { IdeStore } from './useIdeStore'

/** An editor tab as another window reports it. */
export type WindowTab = { id: string; connectionId?: number }

/** How long to wait for other windows to answer. A window that does not answer
 *  in time, for example because the browser suspended it, counts as closed. */
export const OTHER_WINDOWS_TIMEOUT_MS = 250

let requestSeq = 0

/** Answers other windows that ask for this window's tabs, and lets this window
 *  ask them. BroadcastChannel cannot tell how many windows listen, so `query`
 *  always waits for the whole timeout. */
export function createOtherWindows(
  store: Pick<IdeStore, 'getState'>,
  channel: StoreSyncChannel,
  timeoutMs = OTHER_WINDOWS_TIMEOUT_MS,
) {
  const pending = new Map<string, WindowTab[]>()

  function handleMessage(event: MessageEvent) {
    const message = event.data as Record<string, unknown>
    if (typeof message?.requestId !== 'string') return
    if (message.type === 'tabs-request') {
      const tabs = store.getState().tabs.map(({ id, connectionId }) => ({ id, connectionId }))
      channel.postMessage({ type: 'tabs-reply', requestId: message.requestId, tabs })
    } else if (message.type === 'tabs-reply' && Array.isArray(message.tabs)) {
      pending.get(message.requestId)?.push(...(message.tabs as WindowTab[]))
    }
  }

  channel.addEventListener('message', handleMessage)
  return {
    /** The tabs that are open in other windows. */
    async query(): Promise<WindowTab[]> {
      const requestId = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}-${requestSeq++}`
      const tabs: WindowTab[] = []
      pending.set(requestId, tabs)
      channel.postMessage({ type: 'tabs-request', requestId })
      await new Promise((resolve) => setTimeout(resolve, timeoutMs))
      pending.delete(requestId)
      return tabs
    },
    close() {
      channel.removeEventListener('message', handleMessage)
      channel.close()
    },
  }
}

export const OtherWindowTabsContext = createContext<() => Promise<WindowTab[]>>(() =>
  Promise.resolve([]),
)

/** Returns a function that asks the other windows for their open tabs. */
export function useOtherWindowTabs() {
  return useContext(OtherWindowTabsContext)
}
