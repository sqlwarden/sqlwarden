export interface ApiFieldErrors {
  [field: string]: string
}

export class ApiError extends Error {
  status: number
  code?: string
  details?: unknown
  fieldErrors?: ApiFieldErrors

  constructor(
    message: string,
    status: number,
    options?: { code?: string; details?: unknown; fieldErrors?: ApiFieldErrors },
  ) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = options?.code
    this.details = options?.details
    this.fieldErrors = options?.fieldErrors
  }
}

export function isApiError(error: unknown): error is ApiError {
  return error instanceof ApiError
}

export function errorMessage(error: unknown, fallback: string) {
  return error instanceof Error && error.message.trim() !== '' ? error.message : fallback
}

/** True when the backend refused a schema read because the connection has no live session. */
export function isSessionRequired(error: unknown) {
  return isApiError(error) && error.status === 409 && error.code === 'session_required'
}

/** True when the connection was saved in an older format and must be edited before it can connect. */
export function isConnectionNeedsReentry(error: unknown) {
  return isApiError(error) && error.status === 409 && error.code === 'connection_needs_reentry'
}

/** True when a connection change needs `force` because it ends live database sessions. */
export function isConnectionActiveSessions(error: unknown) {
  return isApiError(error) && error.status === 409 && error.code === 'connection_active_sessions'
}

/** True when the connection changed after the caller loaded it; forcing does not help. */
export function isConnectionChanged(error: unknown) {
  return isApiError(error) && error.status === 409 && error.code === 'connection_changed'
}
