import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createOtherWindows, OTHER_WINDOWS_TIMEOUT_MS } from './otherWindows'
import type { StoreSyncChannel } from './storeSync'
import { createIdeStore } from './useIdeStore'

/** Connects windows like BroadcastChannel: a message reaches all but its sender. */
function createHub() {
  const listeners = new Map<StoreSyncChannel, (event: MessageEvent) => void>()
  return (): StoreSyncChannel => {
    const channel: StoreSyncChannel = {
      addEventListener: (_type, listener) => void listeners.set(channel, listener),
      removeEventListener: () => void listeners.delete(channel),
      postMessage: (data) => {
        for (const [target, listener] of listeners) {
          if (target !== channel) listener(new MessageEvent('message', { data }))
        }
      },
      close: vi.fn(),
    }
    return channel
  }
}

describe('createOtherWindows', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  function openWindow(connect: () => StoreSyncChannel, tabIds: string[]) {
    const store = createIdeStore('acme', 1, 'ephemeral')
    for (const id of tabIds) {
      store.getState().openTab({
        id,
        workspaceId: 3,
        title: id,
        kind: 'file',
        content: 'select secret',
        connectionId: 7,
      })
    }
    return createOtherWindows(store, connect())
  }

  async function query(target: ReturnType<typeof createOtherWindows>) {
    const tabs = target.query()
    await vi.advanceTimersByTimeAsync(OTHER_WINDOWS_TIMEOUT_MS)
    return tabs
  }

  it('returns the tabs of all other windows, without their content', async () => {
    const connect = createHub()
    const first = openWindow(connect, ['file:1'])
    openWindow(connect, ['file:2'])
    openWindow(connect, ['file:3'])
    expect(await query(first)).toEqual([
      { id: 'file:2', connectionId: 7 },
      { id: 'file:3', connectionId: 7 },
    ])
  })

  it('returns nothing when no window answers', async () => {
    const connect = createHub()
    const first = openWindow(connect, ['file:1'])
    openWindow(connect, ['file:2']).close()
    expect(await query(first)).toEqual([])
  })
})
