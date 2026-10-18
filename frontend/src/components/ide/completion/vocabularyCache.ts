import {
  getSQLCompletionVocabulary,
  type SQLCompletionSuggestion,
} from '#/lib/api/queries/database'

import { backendEngineId } from '../engines/registry'

const vocabularyCache = new Map<string, Promise<SQLCompletionSuggestion[]>>()

export function normalizedDriver(driver?: string): string {
  const lowered = driver?.toLowerCase()
  return lowered ? backendEngineId(lowered) : 'standard'
}

export function loadVocabulary(driver: string): Promise<SQLCompletionSuggestion[]> {
  const key = normalizedDriver(driver)
  const cached = vocabularyCache.get(key)
  if (cached) return cached
  const pending = getSQLCompletionVocabulary(key)
    .then((result) => result.suggestions)
    // Keep the failed lookup memoized as an empty vocabulary for this page.
    // Otherwise an unavailable endpoint would be retried on every identifier.
    .catch(() => [])
  vocabularyCache.set(key, pending)
  return pending
}

export function clearVocabularyCache(): void {
  vocabularyCache.clear()
}
