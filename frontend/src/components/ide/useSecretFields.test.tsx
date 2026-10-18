import { act, renderHook } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { useSecretFields } from './useSecretFields'

describe('useSecretFields', () => {
  it('starts with every secret empty', () => {
    const { result } = renderHook(() => useSecretFields())

    expect(result.current.bind('password').state).toEqual({ kind: 'empty' })
    expect(result.current.payload).toEqual({})
  })

  it('loads saved states from secret views', () => {
    const { result } = renderHook(() => useSecretFields())

    act(() =>
      result.current.load({
        password: { set: true, source: 'stored', revealable: true },
      }),
    )

    expect(result.current.bind('password').state).toEqual({ kind: 'saved', revealable: true })
    expect(result.current.bind('ssh_password').state).toEqual({ kind: 'empty' })
  })

  it('tracks replaced and cleared secrets in the payload', () => {
    const { result } = renderHook(() => useSecretFields())
    act(() =>
      result.current.load({
        password: { set: true, source: 'stored', revealable: false },
        ssh_password: { set: true, source: 'stored', revealable: false },
      }),
    )

    act(() => result.current.bind('password').dispatch({ type: 'edit', value: 'next' }))
    act(() => result.current.bind('ssh_password').dispatch({ type: 'clear' }))

    expect(result.current.payload).toEqual({ password: 'next', ssh_password: null })

    act(() => result.current.bind('ssh_password').dispatch({ type: 'restore' }))
    expect(result.current.payload).toEqual({ password: 'next' })
  })

  it('resets every secret when loaded without views', () => {
    const { result } = renderHook(() => useSecretFields())
    act(() => result.current.bind('password').dispatch({ type: 'edit', value: 'typed' }))

    act(() => result.current.load(undefined))

    expect(result.current.bind('password').state).toEqual({ kind: 'empty' })
  })

  it('binds reveal to the named secret and omits it without a reveal function', async () => {
    const reveal = vi.fn().mockResolvedValue('hunter2')
    const { result } = renderHook(() => useSecretFields({ reveal }))

    await expect(result.current.bind('password').reveal?.()).resolves.toBe('hunter2')
    expect(reveal).toHaveBeenCalledWith('password')

    const { result: bare } = renderHook(() => useSecretFields())
    expect(bare.current.bind('password').reveal).toBeUndefined()
  })
})
