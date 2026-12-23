import { useState, type DragEvent } from 'react'
import * as Y from 'yjs'
import { Icon, FileTypeIcon, type AppIcon, type FileTypeIconName } from '#/lib/icons'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '#/components/ui/dialog'
import { Button } from '#/components/ui/button'
import { ContextMenu } from '#/components/ui/context-menu'
import { copyWithToast } from './contextMenus/clipboard'
import { buildTabMenu } from './contextMenus/tabMenu'
import type { Workspace } from '#/lib/api/types'
import { cn } from '#/lib/utils'
import {
  useIde,
  useIdeStoreApi,
  DEFAULT_CONSOLE_CONTENT,
  type EditorTab,
  type TabKind,
} from './useIdeStore'
import { allGroups, tabsToClose, type GroupNode, type SplitDirection } from './ideLayout'
import { DriverBadge } from './DriverBadge'
import { Tip } from './schema-diagram/Tip'
import { useTabCloseGuard } from './useTabCloseGuard'
import { useTabStripOverflow } from './useTabStripOverflow'
import { workspaceFileIcon } from './workspaceFileIcon'

type IdeTabBarProps = {
  orgSlug: string
  workspace: Workspace
  group: GroupNode
  focused: boolean
  onFocus: () => void
}

const TAB_ICONS: Record<TabKind, AppIcon> = {
  scratch: 'terminal',
  file: 'file-01',
  connection: 'database',
  object: 'table',
  diagram: 'flow-connection',
}

export type TabIcon = { kind: 'app'; name: AppIcon } | { kind: 'file-type'; name: FileTypeIconName }

/** Returns the icon shown for a tab in the tab strip. File tabs resolve a
 *  type-specific icon (SQL, CSV, ...) from their name and metadata, same as
 *  the Files explorer; other tab kinds use a fixed icon per kind. */
export function tabIcon(tab: EditorTab): TabIcon {
  if (tab.kind !== 'file') return { kind: 'app', name: TAB_ICONS[tab.kind] }
  return {
    kind: 'file-type',
    name: workspaceFileIcon({
      name: tab.title,
      media_type: tab.fileMediaType,
      file_kind: tab.fileKind,
    }),
  }
}

export function requiresCloseConfirmation(
  tab: EditorTab,
  running: boolean,
  instances: number,
): boolean {
  if (instances > 1) return false
  const hasConsoleContent = tab.kind === 'scratch' && tab.content.trim() !== ''
  return running || (tab.kind === 'file' && Boolean(tab.isDirty)) || hasConsoleContent
}

export function IdeTabBar({ orgSlug, workspace, group, focused, onFocus }: IdeTabBarProps) {
  const [pendingCloseTabId, setPendingCloseTabId] = useState<string | null>(null)

  const tabs = useIde((s) => s.tabs)
  const runningTabs = useIde((s) => s.runningTabs)
  const store = useIdeStoreApi()
  const openConsole = useIde((s) => s.openConsole)
  const closeTabInstance = useIde((s) => s.closeTabInstance)
  const setActiveTab = useIde((s) => s.setActiveTab)
  const moveTab = useIde((s) => s.moveTab)
  const splitActiveTab = useIde((s) => s.splitActiveTab)
  const draggingTab = useIde((s) => s.draggingTab)
  const setDraggingTab = useIde((s) => s.setDraggingTab)
  const { guardTabClose, tabCloseDialog } = useTabCloseGuard(orgSlug, workspace.id)

  const activeTabId = group.activeTabId
  const groupTabs = group.tabIds
    .map((id) => tabs.find((t) => t.id === id))
    .filter((t): t is EditorTab => Boolean(t))

  const overflow = useTabStripOverflow(activeTabId, groupTabs.length)

  function handleNewConsole() {
    onFocus() // open the new console into this group
    const tmpDoc = new Y.Doc()
    tmpDoc.getText('content').insert(0, DEFAULT_CONSOLE_CONTENT)
    const yState = Array.from(Y.encodeStateAsUpdate(tmpDoc))
    tmpDoc.destroy()
    openConsole(workspace, yState)
  }

  function instancesOf(tabId: string): number {
    const root = store.getState().layout[workspace.id]
    return root ? allGroups(root).filter((g) => g.tabIds.includes(tabId)).length : 1
  }

  // Reads live store state: with an open transaction this runs after the user
  // answered, when this render's state is stale.
  function closeOrConfirm(tabId: string) {
    const { tabs: liveTabs, runningTabs: liveRunning } = store.getState()
    const tab = liveTabs.find((t) => t.id === tabId)
    if (!tab) return
    if (requiresCloseConfirmation(tab, Boolean(liveRunning[tabId]), instancesOf(tabId))) {
      setPendingCloseTabId(tabId)
    } else {
      closeTabInstance(group.id, tabId)
    }
  }

  // Tabs that need confirmation stay open (one dialog at a time) rather than
  // closing silently. Closing a pane of a tab that another pane still shows
  // does not close the tab, so its transaction needs no question.
  function handleClose(ids: string[]) {
    const closing = ids.filter((id) => instancesOf(id) <= 1)
    ids.filter((id) => !closing.includes(id)).forEach(closeOrConfirm)
    guardTabClose(closing, (allowed) => allowed.forEach(closeOrConfirm))
  }

  // Dropping anywhere in this group's tab bar (empty area included) moves the
  // dragged tab into this group at the end — a forgiving, full-width drop zone.
  function handleBarDragOver(e: DragEvent<HTMLDivElement>) {
    if (!draggingTab || e.target !== e.currentTarget) return
    e.preventDefault()
    const last = groupTabs[groupTabs.length - 1]
    if (!last || (draggingTab.fromGroupId === group.id && draggingTab.tabId === last.id)) return
    moveTab(draggingTab.fromGroupId, draggingTab.tabId, group.id, last.id, 'after')
  }

  const pendingCloseTab = pendingCloseTabId ? tabs.find((t) => t.id === pendingCloseTabId) : null
  const pendingCloseRunning = pendingCloseTab ? !!runningTabs[pendingCloseTab.id] : false
  const pendingCloseIsConsole = !pendingCloseRunning && pendingCloseTab?.kind === 'scratch'

  return (
    <>
      <div
        className={cn(
          'flex h-9 shrink-0 items-end bg-editor-tab-strip shadow-[inset_0_-1px_0_var(--color-border)]',
          draggingTab && 'bg-accent/30',
        )}
        onDragOver={handleBarDragOver}
      >
        {(overflow.canScrollLeft || overflow.canScrollRight) && (
          <div className="flex h-9 shrink-0 items-center border-r border-border">
            <ScrollChevron
              direction="left"
              disabled={!overflow.canScrollLeft}
              onClick={() => overflow.scroll(-1)}
            />
            <ScrollChevron
              direction="right"
              disabled={!overflow.canScrollRight}
              onClick={() => overflow.scroll(1)}
            />
          </div>
        )}
        <div
          ref={overflow.scrollRef}
          onDragOver={handleBarDragOver}
          onWheel={overflow.handleWheel}
          className="flex min-w-0 items-end overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
        >
          {groupTabs.map((tab) => (
            <TabItem
              key={tab.id}
              tab={tab}
              active={tab.id === activeTabId}
              focused={focused}
              isRunning={!!runningTabs[tab.id]}
              tabIds={group.tabIds}
              onActivate={() => setActiveTab(group.id, tab.id)}
              onClose={() => handleClose([tab.id])}
              onCloseMany={handleClose}
              onSplit={(direction) => splitActiveTab(workspace.id, group.id, tab.id, direction)}
              onDragStart={() => {
                setActiveTab(group.id, tab.id)
                setDraggingTab({ tabId: tab.id, fromGroupId: group.id })
              }}
              onDragOverReorder={(position) => {
                if (
                  draggingTab &&
                  !(draggingTab.tabId === tab.id && draggingTab.fromGroupId === group.id)
                ) {
                  moveTab(draggingTab.fromGroupId, draggingTab.tabId, group.id, tab.id, position)
                }
              }}
              onDragEnd={() => setDraggingTab(null)}
            />
          ))}
        </div>
        <Tip label="New SQL console">
          <button
            type="button"
            onClick={handleNewConsole}
            className="flex h-9 w-8 shrink-0 items-center justify-center border-l border-border text-muted-foreground transition-colors hover:bg-editor/50 hover:text-foreground"
            aria-label="New SQL console"
          >
            <Icon name="plus-sign" size={13} />
          </button>
        </Tip>
      </div>

      {pendingCloseTab && (
        <Dialog
          open={true}
          onOpenChange={(open) => {
            if (!open) setPendingCloseTabId(null)
          }}
        >
          <DialogContent className="sm:max-w-sm">
            <DialogHeader>
              <DialogTitle>
                {pendingCloseRunning
                  ? 'Query still running'
                  : pendingCloseIsConsole
                    ? 'Close console?'
                    : 'Close without saving?'}
              </DialogTitle>
            </DialogHeader>
            <p className="text-sm text-pretty text-muted-foreground">
              {pendingCloseRunning ? (
                <>
                  A query is still running in{' '}
                  <strong className="text-foreground">{pendingCloseTab.title}</strong>. Closing will
                  cancel the request.
                </>
              ) : pendingCloseIsConsole ? (
                <>
                  Content of <strong className="text-foreground">{pendingCloseTab.title}</strong> is
                  not saved and will be permanently lost.
                </>
              ) : (
                <>
                  Unsaved changes to{' '}
                  <strong className="text-foreground">{pendingCloseTab.title}</strong> will be lost.
                </>
              )}
            </p>
            <DialogFooter>
              <Button variant="outline" onClick={() => setPendingCloseTabId(null)}>
                Cancel
              </Button>
              <Button
                variant="destructive"
                onClick={() => {
                  setPendingCloseTabId(null)
                  // A script can have opened a transaction since the user was
                  // asked, so the guard decides again.
                  const tabId = pendingCloseTab.id
                  if (instancesOf(tabId) > 1) closeTabInstance(group.id, tabId)
                  else guardTabClose([tabId], () => closeTabInstance(group.id, tabId))
                }}
              >
                Close anyway
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}

      {tabCloseDialog}
    </>
  )
}

function ScrollChevron({
  direction,
  disabled,
  onClick,
}: {
  direction: 'left' | 'right'
  disabled?: boolean
  onClick: () => void
}) {
  return (
    <button
      type="button"
      disabled={disabled}
      onClick={onClick}
      aria-label={direction === 'left' ? 'Scroll tabs left' : 'Scroll tabs right'}
      className={cn(
        'flex h-9 w-7 shrink-0 items-center justify-center text-muted-foreground transition-colors',
        disabled ? 'opacity-35' : 'hover:bg-editor/50 hover:text-foreground',
      )}
    >
      <Icon
        name="chevron-right"
        size={14}
        className={direction === 'left' ? 'rotate-180' : undefined}
      />
    </button>
  )
}

function TabItem({
  tab,
  tabIds,
  active,
  focused,
  isRunning,
  onActivate,
  onClose,
  onCloseMany,
  onSplit,
  onDragStart,
  onDragOverReorder,
  onDragEnd,
}: {
  tab: EditorTab
  tabIds: string[]
  active: boolean
  focused: boolean
  isRunning: boolean
  onActivate: () => void
  onClose: () => void
  onCloseMany: (ids: string[]) => void
  onSplit: (direction: SplitDirection) => void
  onDragStart: () => void
  onDragOverReorder: (position: 'before' | 'after') => void
  onDragEnd: () => void
}) {
  const icon = tabIcon(tab)
  const others = tabsToClose('others', tabIds, tab.id)
  const right = tabsToClose('right', tabIds, tab.id)
  const menuItems = buildTabMenu({
    isConsole: tab.kind === 'scratch',
    hasOthers: others.length > 0,
    hasRight: right.length > 0,
    onClose,
    onCloseOthers: () => onCloseMany(others),
    onCloseRight: () => onCloseMany(right),
    onCloseAll: () => onCloseMany(tabsToClose('all', tabIds, tab.id)),
    onSplitRight: () => onSplit('right'),
    onSplitDown: () => onSplit('down'),
    onCopyName: () => copyWithToast(tab.title),
  })

  return (
    <ContextMenu items={menuItems} className="shrink-0">
      <div
        role="tab"
        data-tab-id={tab.id}
        aria-selected={active}
        tabIndex={0}
        draggable
        onClick={onActivate}
        onKeyDown={(e) => e.key === 'Enter' && onActivate()}
        onDragStart={(e) => {
          e.dataTransfer.effectAllowed = 'move'
          e.dataTransfer.setData('text/plain', tab.id)
          onDragStart()
        }}
        onDragOver={(e) => {
          e.preventDefault()
          e.dataTransfer.dropEffect = 'move'
          const rect = e.currentTarget.getBoundingClientRect()
          onDragOverReorder(e.clientX > rect.left + rect.width / 2 ? 'after' : 'before')
        }}
        onDragEnd={onDragEnd}
        className={cn(
          'group relative flex h-9 max-w-52 shrink-0 cursor-pointer select-none items-center gap-1 border-r border-border pl-2.5 pr-1',
          active
            ? cn(
                'bg-editor text-foreground after:absolute after:left-0 after:right-0 after:top-0 after:h-[2px]',
                focused ? 'after:bg-primary' : 'after:bg-border',
              )
            : 'text-muted-foreground hover:bg-editor/50 hover:text-foreground',
        )}
      >
        {isRunning ? (
          <Icon name="loading-03" size={13} className="shrink-0 animate-spin text-primary" />
        ) : (tab.kind === 'connection' || tab.kind === 'scratch') && tab.driver ? (
          <DriverBadge driver={tab.driver} size="sm" className="shrink-0 opacity-70" />
        ) : icon.kind === 'app' ? (
          <Icon name={icon.name} size={13} className="shrink-0 opacity-60" />
        ) : (
          <FileTypeIcon name={icon.name} size={13} className="shrink-0 opacity-60" />
        )}
        {/* Native title keeps per-tab hover hints cheap — no tooltip component per tab. */}
        <span className="min-w-0 flex-1 truncate text-xs" title={tab.subtitle ?? tab.title}>
          {tab.isDirty && <span className="mr-1 text-primary">●</span>}
          {tab.title}
        </span>
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation()
            onClose()
          }}
          title="Close tab"
          aria-label={`Close ${tab.title}`}
          className={cn(
            'relative flex size-5 shrink-0 items-center justify-center rounded transition-colors',
            'before:absolute before:-inset-1 before:content-[""]',
            'hover:bg-muted hover:text-foreground',
            active ? 'opacity-100' : 'opacity-0 group-hover:opacity-100',
          )}
        >
          <Icon name="cancel-01" size={11} />
        </button>
      </div>
    </ContextMenu>
  )
}
