import { useEffect } from 'react'
import { openTransactionConnections } from './openTransactions'
import { useIde } from './useIdeStore'

/** Makes the browser ask before it closes or reloads the page while `active`.
 *  Browsers show their own text, and only after the user has used the page. */
export function useUnloadWarning(active: boolean) {
  useEffect(() => {
    if (!active) return
    function warnBeforeUnload(e: BeforeUnloadEvent) {
      e.preventDefault()
      e.returnValue = ''
    }
    window.addEventListener('beforeunload', warnBeforeUnload)
    return () => window.removeEventListener('beforeunload', warnBeforeUnload)
  }, [active])
}

/** Warns before the page closes or reloads while a transaction is open. */
export function useOpenTransactionWarning() {
  useUnloadWarning(useIde((state) => openTransactionConnections(state).length > 0))
}
