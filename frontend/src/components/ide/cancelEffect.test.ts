import { describe, expect, it } from 'vitest'
import { ApiError } from '#/lib/api/errors'
import { cancelEffectOf, cancelEffectText } from './cancelEffect'

describe('cancelEffectText', () => {
  it.each([
    [{}, 'Oracle', undefined],
    [
      { transactionRolledBack: true },
      'SQL Server',
      'SQL Server also rolled back your open transaction.',
    ],
    [
      { transactionRolledBack: true },
      undefined,
      'The database also rolled back your open transaction.',
    ],
    [{ sessionClosed: true }, 'Oracle', 'Your Oracle database session was closed.'],
    [
      { sessionClosed: true, transactionRolledBack: true, wasManual: true },
      'Oracle',
      'Your Oracle database session was closed. Your open transaction, with any uncommitted changes, is rolled back once Oracle has ended the query, and can hold locks until then. After you reconnect, the connection is in auto-commit mode.',
    ],
  ])('describes %j on %s', (effect, product, text) => {
    expect(cancelEffectText(effect, product)).toBe(text)
  })
})

describe('cancelEffectOf', () => {
  it('reads the details of an answer, and knows nothing about an aborted request', () => {
    const error = new ApiError('Cancelled.', 499, {
      details: { session_closed: true, transaction_rolled_back: true },
    })
    expect(cancelEffectOf(error)).toEqual({ sessionClosed: true, transactionRolledBack: true })
    expect(cancelEffectOf(new ApiError('Cancelled.', 499))).toEqual({})
    expect(cancelEffectOf(new DOMException('', 'AbortError'))).toBeUndefined()
  })
})
