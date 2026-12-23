import { useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { allOrgWorkspaceConnectionsQueryOptions } from '#/lib/api/query'
import { transactionsLosingLastTab } from './openTransactions'
import { useOtherWindowTabs } from './otherWindows'
import { TransactionGuardDialog } from './TransactionGuardDialog'
import { useIde, useIdeStoreApi } from './useIdeStore'
import { useTransactionMode } from './useTransactionMode'

type Question = { connectionId: number; answer: (resolved: boolean) => void }

/**
 * Guards the open transactions of tabs that are about to close. Closing the
 * last editor tab of a connection, in any pane or window, would leave its
 * transaction without a place to commit or roll it back, so `guardTabClose` asks
 * first, once per connection.
 *
 * `guardTabClose(tabIds, close)` calls `close` with the tabs that may close, or
 * not at all when none may: the tabs of a connection stay open when the user
 * cancels or when the commit or rollback fails. It calls `close` synchronously
 * when there is nothing to ask. The caller renders `tabCloseDialog`.
 */
export function useTabCloseGuard(orgSlug: string, workspaceId: number) {
  const store = useIdeStoreApi()
  const queryClient = useQueryClient()
  const otherWindowTabs = useOtherWindowTabs()
  const [question, setQuestion] = useState<Question | null>(null)
  const asking = useRef(false)

  const connectionId = question?.connectionId
  const sessionId = useIde((s) =>
    connectionId === undefined ? undefined : s.sessions[connectionId],
  )
  const transaction = useTransactionMode(orgSlug, workspaceId, connectionId, sessionId)

  function ask(id: number): Promise<boolean> {
    return new Promise((resolve) => {
      setQuestion({
        connectionId: id,
        answer: (resolved) => {
          setQuestion(null)
          resolve(resolved)
        },
      })
    })
  }

  async function guardAsync(closing: Set<string>, close: (tabIds: string[]) => void) {
    asking.current = true
    try {
      const others = await otherWindowTabs()
      for (const id of transactionsLosingLastTab(store.getState(), closing, others)) {
        if (await ask(id)) continue
        for (const tab of store.getState().tabs) {
          if (tab.connectionId === id) closing.delete(tab.id)
        }
      }
    } finally {
      asking.current = false
    }
    if (closing.size > 0) close([...closing])
  }

  function guardTabClose(tabIds: string[], close: (tabIds: string[]) => void) {
    if (asking.current || tabIds.length === 0) return
    const closing = new Set(tabIds)
    if (transactionsLosingLastTab(store.getState(), closing, []).length === 0) {
      close(tabIds)
      return
    }
    void guardAsync(closing, close)
  }

  /** useTransactionMode has already reported a failure. */
  function resolveWith(run: () => Promise<void>) {
    if (!question) return
    run().then(
      () => question.answer(true),
      () => question.answer(false),
    )
  }

  const connectionName = question
    ? queryClient
        .getQueryData(allOrgWorkspaceConnectionsQueryOptions(orgSlug, workspaceId).queryKey)
        ?.items.find((connection) => connection.id === question.connectionId)?.name
    : undefined

  const tabCloseDialog = question && (
    <TransactionGuardDialog
      key={question.connectionId}
      open
      reason="close-tab"
      connectionName={connectionName}
      pendingStatements={transaction.state.pendingStatements}
      pending={transaction.pending}
      onCancelPending={transaction.cancelPending}
      onOpenChange={(open) => {
        if (!open) question.answer(false)
      }}
      onCommit={() => resolveWith(transaction.commit)}
      onRollback={() => resolveWith(transaction.rollback)}
    />
  )

  return { guardTabClose, tabCloseDialog }
}
