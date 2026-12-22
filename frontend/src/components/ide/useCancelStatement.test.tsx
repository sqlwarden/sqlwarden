import type { PropsWithChildren } from 'react'
import { renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createIdeStore, IdeStoreContext } from './useIdeStore'
import { CANCEL_GIVE_UP_MS, CANCEL_RETRY_MS, useCancelStatement } from './useCancelStatement'

const mocks = vi.hoisted(() => ({ cancel: vi.fn() }))

vi.mock('#/lib/api/query', () => ({ cancelConnectionStatement: mocks.cancel }))

function setup() {
  const store = createIdeStore('acme', 1, 'ephemeral')
  store.getState().setSession(7, 'session-7')
  const wrapper = ({ children }: PropsWithChildren) => (
    <IdeStoreContext.Provider value={store}>{children}</IdeStoreContext.Provider>
  )
  return renderHook(() => useCancelStatement('acme', 3), { wrapper }).result.current
}

describe('useCancelStatement', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    mocks.cancel.mockReset().mockResolvedValue(undefined)
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('asks the server and leaves the request open to report the outcome', async () => {
    const controller = new AbortController()
    const settle = setup()(7, controller)

    expect(mocks.cancel).toHaveBeenCalledWith('acme', 3, 7, 'session-7')
    settle()
    await vi.advanceTimersByTimeAsync(CANCEL_GIVE_UP_MS * 2)
    expect(mocks.cancel).toHaveBeenCalledTimes(1)
    expect(controller.signal.aborted).toBe(false)
  })

  it('repeats the cancel until it gives up and aborts the request', async () => {
    const controller = new AbortController()
    setup()(7, controller)

    await vi.advanceTimersByTimeAsync(CANCEL_RETRY_MS)
    expect(mocks.cancel).toHaveBeenCalledTimes(2)
    expect(controller.signal.aborted).toBe(false)

    await vi.advanceTimersByTimeAsync(CANCEL_GIVE_UP_MS)
    expect(controller.signal.aborted).toBe(true)
    const calls = mocks.cancel.mock.calls.length
    await vi.advanceTimersByTimeAsync(CANCEL_GIVE_UP_MS)
    expect(mocks.cancel).toHaveBeenCalledTimes(calls)
  })

  it('aborts at once when the connection has no session', () => {
    const controller = new AbortController()
    setup()(8, controller)

    expect(mocks.cancel).not.toHaveBeenCalled()
    expect(controller.signal.aborted).toBe(true)
  })

  it('aborts when the cancel request fails', async () => {
    mocks.cancel.mockRejectedValue(new Error('unreachable'))
    const controller = new AbortController()
    setup()(7, controller)

    await vi.advanceTimersByTimeAsync(0)
    expect(controller.signal.aborted).toBe(true)
  })
})
