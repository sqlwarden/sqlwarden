import type { ApiClientOptions } from '#/lib/api/client'

/** The outcome of an update or a removal that can end database sessions. */
export interface AccessChange {
  /** The change is saved, but some database sessions it ends are still open. */
  sessionsPending: boolean
}

export interface RecordUpdate<T> extends AccessChange {
  /** The record as saved, or undefined when the account may update it but not read it. */
  record: T | undefined
}

type SendOptions = Pick<ApiClientOptions, 'onStatus'>

/** Sends a change whose 202 status means that ending database sessions is still pending. */
async function sendAccessChange<T>(send: (options: SendOptions) => Promise<T>) {
  let status = 0
  const body = await send({ onStatus: (value) => (status = value) })
  return { body, sessionsPending: status === 202 }
}

/**
 * Sends an update that can end database sessions. The body is the record,
 * pending or not. An account that cannot read the record gets no body, or only
 * `session_revocation`.
 */
export async function sendRecordUpdate<T extends object>(
  send: (options: SendOptions) => Promise<T | undefined>,
): Promise<RecordUpdate<T>> {
  const { body, sessionsPending } = await sendAccessChange(send)
  return {
    record: body && !('session_revocation' in body) ? body : undefined,
    sessionsPending,
  }
}

/** Sends a removal that can end database sessions. */
export async function sendRemoval(
  send: (options: SendOptions) => Promise<unknown>,
): Promise<AccessChange> {
  const { sessionsPending } = await sendAccessChange(send)
  return { sessionsPending }
}
