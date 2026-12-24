import { isApiError } from '#/lib/api/errors'
import { findFrontendEngine } from './engines/registry'
import type { IdeState } from './useIdeStore'

/** What a cancel ended besides the query. */
export type CancelEffect = {
  sessionClosed?: boolean
  /** A transaction from before the query is gone. */
  transactionRolledBack?: boolean
  /** The session that ended was in manual commit mode. */
  wasManual?: boolean
}

/** The effect a cancelled statement or page reports, or undefined when the
 *  error does not come from the server. */
export function cancelEffectOf(error: unknown): CancelEffect | undefined {
  if (!isApiError(error)) return undefined
  const details = (error.details ?? {}) as {
    session_closed?: unknown
    transaction_rolled_back?: unknown
  }
  return {
    ...(details.session_closed === true && { sessionClosed: true }),
    ...(details.transaction_rolled_back === true && { transactionRolledBack: true }),
  }
}

/** The product name of the database behind a connection, such as "Oracle". */
export function databaseProduct(
  state: Pick<IdeState, 'tabs'>,
  connectionId: number,
): string | undefined {
  const driver = state.tabs.find((tab) => tab.connectionId === connectionId && tab.driver)?.driver
  return driver ? findFrontendEngine(driver)?.label : undefined
}

/** Says what a cancel ended besides the query, or returns undefined when it
 *  ended nothing else. */
export function cancelEffectText(effect: CancelEffect, product?: string): string | undefined {
  if (!effect.sessionClosed) {
    return effect.transactionRolledBack
      ? `${product ?? 'The database'} also rolled back your open transaction.`
      : undefined
  }
  const session = product ? `Your ${product} database session` : 'Your database session'
  const closed = effect.transactionRolledBack
    ? `${session} was closed. Your open transaction, with any uncommitted changes, is rolled back once ${product ?? 'the database'} has ended the query, and can hold locks until then.`
    : `${session} was closed.`
  return effect.wasManual
    ? `${closed} After you reconnect, the connection is in auto-commit mode.`
    : closed
}
