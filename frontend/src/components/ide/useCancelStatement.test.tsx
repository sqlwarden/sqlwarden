import type { PropsWithChildren } from 'react'
import { renderHook } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createIdeStore, IdeStoreContext } from './useIdeStore'
import { useCancelStatement } from './useCancelStatement'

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
    mocks.cancel.mockReset().mockResolvedValue(undefined)
  })

  it('cancels the statement on the connection session and aborts the request', () => {
    const cancel = setup()
    const controller = new AbortController()

    cancel(7, controller)

    expect(mocks.cancel).toHaveBeenCalledWith('acme', 3, 7, 'session-7')
    expect(controller.signal.aborted).toBe(true)
  })

  it('only aborts when the connection has no session', () => {
    const cancel = setup()
    const controller = new AbortController()

    cancel(8, controller)

    expect(mocks.cancel).not.toHaveBeenCalled()
    expect(controller.signal.aborted).toBe(true)
  })

  it('swallows a rejected cancel request', async () => {
    const cancel = setup()
    mocks.cancel.mockRejectedValue(new Error('conflict'))
    const controller = new AbortController()

    expect(() => cancel(7, controller)).not.toThrow()
    await Promise.resolve()
    expect(controller.signal.aborted).toBe(true)
  })

  it('swallows a synchronous cancel failure and still aborts', () => {
    const cancel = setup()
    mocks.cancel.mockImplementation(() => {
      throw new Error('boom')
    })
    const controller = new AbortController()

    expect(() => cancel(7, controller)).not.toThrow()
    expect(controller.signal.aborted).toBe(true)
  })

  it('does nothing without a controller or connection', () => {
    const cancel = setup()
    expect(() => cancel(undefined, undefined)).not.toThrow()
    expect(mocks.cancel).not.toHaveBeenCalled()
  })
})
