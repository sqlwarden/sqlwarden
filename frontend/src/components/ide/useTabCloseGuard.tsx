import { useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { allOrgWorkspaceConnectionsQueryOptions } from '#/lib/api/query'
import { closesInEveryWindow, transactionsLosingLastTab } from './openTransactions'
import { useOtherWindowTabs } from './otherWindows'
import { TransactionGuardDialog, type TransactionGuardReason } from './TransactionGuardDialog'
import { cancelDiscardsChanges, runningBatch } from './runningBatches'
import { useCancelQuestion } from './useCancelQuestion'
import { useIde, useIdeStoreApi } from './useIdeStore'
import { useCancelRunning } from './useStatementRunner'
import { useTransactionMode } from './useTransactionMode'

type LeaveReason = Extract<TransactionGuardReason, 'close-tab' | 'switch-connection'>

type Question = {
  connectionId: number
  reason: LeaveReason
  answer: (resolved: boolean) => void
}

/**
 * Guards the open transactions of tabs that are about to close or to switch to
 * another connection. When the last editor tab of a connection, in any pane or
 * window, leaves it, its transaction has no place left to commit or roll it
 * back, so the guard asks first, once per connection. It also asks before it
 * closes a tab whose running query cannot be cancelled without losing changes.
 *
 * `guardTabClose(tabIds, close)` calls `close` with the tabs that may close, or
 * not at all when none may: the tabs of a connection stay open when the user
 * cancels or when the commit or rollback fails. It calls `close` synchronously
 * when there is nothing to ask. `guardConnectionSwitch(tabId, switchConnection)`
 * does the same for a tab that switches. The caller renders `tabCloseDialog`.
 */
export function useTabCloseGuard(orgSlug: string, workspaceId: number) {
  const store = useIdeStoreApi()
  const queryClient = useQueryClient()
  const otherWindowTabs = useOtherWindowTabs()
  const [question, setQuestion] = useState<Question | null>(null)
  const asking = useRef(false)
  const { askBeforeCancel, cancelDialog } = useCancelQuestion()
  const cancelRunning = useCancelRunning(orgSlug, workspaceId)

  const connectionId = question?.connectionId
  const sessionId = useIde((s) =>
    connectionId === undefined ? undefined : s.sessions[connectionId],
  )
  const transaction = useTransactionMode(orgSlug, workspaceId, connectionId, sessionId)

  function ask(id: number, reason: LeaveReason): Promise<boolean> {
    return new Promise((resolve) => {
      setQuestion({
        connectionId: id,
        reason,
        answer: (resolved) => {
          setQuestion(null)
          resolve(resolved)
        },
      })
    })
  }

  async function guardAsync(
    leaving: Set<string>,
    reason: LeaveReason,
    leave: (tabIds: string[]) => void,
  ) {
    asking.current = true
    try {
      // A console closes in every window, but switches only in this one.
      const remaining = (await otherWindowTabs()).filter(
        (tab) =>
          reason === 'switch-connection' || !leaving.has(tab.id) || !closesInEveryWindow(tab.id),
      )
      for (const id of transactionsLosingLastTab(store.getState(), leaving, remaining)) {
        if (await ask(id, reason)) continue
        for (const tab of store.getState().tabs) {
          if (tab.connectionId === id) leaving.delete(tab.id)
        }
      }
      if (reason === 'close-tab') await cancelQueries(leaving)
    } finally {
      asking.current = false
    }
    if (leaving.size > 0) leave([...leaving])
  }

  /** Asks for each tab whose running query cannot be cancelled without losing
   *  changes, and keeps the tab if the user wants it to go on. The answer about
   *  the transaction can have made that question needless. */
  async function cancelQueries(leaving: Set<string>) {
    for (const tabId of [...leaving]) {
      if (!cancelDiscardsChanges(store.getState(), tabId)) continue
      const batch = runningBatch(store.getState(), tabId)
      const answer = await askBeforeCancel(tabId)
      if (answer === 'keep-running') leaving.delete(tabId)
      if (answer !== 'cancel' || !batch) continue
      batch.tabCloses = true
      cancelRunning(tabId)
      await batch.ended
    }
  }

  function guard(tabIds: string[], reason: LeaveReason, leave: (tabIds: string[]) => void) {
    if (asking.current || tabIds.length === 0) return
    const leaving = new Set(tabIds)
    const state = store.getState()
    const cancelAsks =
      reason === 'close-tab' && tabIds.some((tabId) => cancelDiscardsChanges(state, tabId))
    if (!cancelAsks && transactionsLosingLastTab(state, leaving, []).length === 0) {
      leave(tabIds)
      return
    }
    void guardAsync(leaving, reason, leave)
  }

  function guardTabClose(tabIds: string[], close: (tabIds: string[]) => void) {
    guard(tabIds, 'close-tab', close)
  }

  function guardConnectionSwitch(tabId: string, switchConnection: () => void) {
    guard([tabId], 'switch-connection', switchConnection)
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

  const tabCloseDialog = question ? (
    <TransactionGuardDialog
      key={question.connectionId}
      open
      reason={question.reason}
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
  ) : (
    cancelDialog
  )

  return { guardTabClose, guardConnectionSwitch, tabCloseDialog }
}
