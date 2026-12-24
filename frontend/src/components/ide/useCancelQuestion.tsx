import { useState } from 'react'
import { toast } from 'sonner'
import { databaseProduct } from './cancelEffect'
import { CancelQueryDialog } from './CancelQueryDialog'
import { cancelDiscardsChanges, runningBatch } from './runningBatches'
import { useIdeStoreApi } from './useIdeStore'

type Answer = 'cancel' | 'keep-running' | 'ended'

type Question = { product?: string; answer: (answer: Answer) => void }

/**
 * Asks before a cancel that would cost the user uncommitted changes. The
 * question closes by itself when the query ends first. The caller renders
 * `cancelDialog`.
 */
export function useCancelQuestion() {
  const store = useIdeStoreApi()
  const [question, setQuestion] = useState<Question | null>(null)

  /** Resolves to `ended` when the query ended before the user answered. */
  function askBeforeCancel(tabId: string): Promise<Answer> {
    const state = store.getState()
    const batch = runningBatch(state, tabId)
    if (!batch) return Promise.resolve('ended')
    return new Promise((resolve) => {
      const asked: Question = {
        product: databaseProduct(state, batch.connectionId),
        answer: (answer) => {
          setQuestion((current) => (current === asked ? null : current))
          resolve(answer)
        },
      }
      setQuestion(asked)
      void batch.ended.then(() => asked.answer('ended'))
    })
  }

  /** Calls `cancel` at once when nothing would be lost, and otherwise only if
   *  the user agrees. */
  async function requestCancel(tabId: string, cancel: () => void) {
    if (!cancelDiscardsChanges(store.getState(), tabId)) {
      cancel()
      return
    }
    const answer = await askBeforeCancel(tabId)
    if (answer === 'cancel') cancel()
    if (answer === 'ended')
      toast.info('The query ended before you answered. Nothing was cancelled.')
  }

  const cancelDialog = question && (
    <CancelQueryDialog
      product={question.product}
      onKeepRunning={() => question.answer('keep-running')}
      onConfirm={() => question.answer('cancel')}
    />
  )

  return { askBeforeCancel, requestCancel, cancelDialog }
}
