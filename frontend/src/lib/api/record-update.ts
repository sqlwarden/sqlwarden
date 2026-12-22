import type { ApiClientOptions } from '#/lib/api/client'

/** The outcome of an update that can end database sessions. */
export interface RecordUpdate<T> {
  /** The record as saved, or undefined when the account may update it but not read it. */
  record: T | undefined
  /** The update is saved, but some database sessions it ends are still open. */
  sessionsPending: boolean
}

type SendOptions = Pick<ApiClientOptions, 'onStatus'>

/**
 * Sends an update whose 202 status means that ending database sessions is still
 * pending. The body is the record in both cases. An account that cannot read
 * the record gets no body, or only `session_revocation`.
 */
export async function sendRecordUpdate<T extends object>(
  send: (options: SendOptions) => Promise<T | undefined>,
): Promise<RecordUpdate<T>> {
  let status = 0
  const body = await send({ onStatus: (value) => (status = value) })
  return {
    record: body && !('session_revocation' in body) ? body : undefined,
    sessionsPending: status === 202,
  }
}
