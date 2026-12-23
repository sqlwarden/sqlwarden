import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import {
  deletePrivateWorkspaceFile,
  duplicatePrivateWorkspaceFile,
  getPrivateWorkspaceFileContent,
  renamePrivateWorkspaceFile,
  renameSharedWorkspaceFile,
} from '#/lib/api/files'
import { ApiError } from '#/lib/api/errors'
import { queryKeys } from '#/lib/api/query-keys'
import type { Workspace, WorkspaceFile } from '#/lib/api/types'
import { saveTextAsWithPicker } from './saveFile'
import { useTabCloseGuard } from './useTabCloseGuard'
import { activeTabId as selectActiveTabId, newFileTab, useIde } from './useIdeStore'

export function useFileActions(
  orgSlug: string,
  workspace: Workspace,
  visibility: 'private' | 'shared',
) {
  const openTab = useIde((state) => state.openTab)
  const openTabToSide = useIde((state) => state.openTabToSide)
  const closeTab = useIde((state) => state.closeTab)
  const renameTabByFileId = useIde((state) => state.renameTabByFileId)
  const activeFileId = useIde((state) => {
    const id = selectActiveTabId(state, workspace.id)
    const tab = state.tabs.find((candidate) => candidate.id === id)
    return tab?.kind === 'file' ? tab.fileId : undefined
  })
  const queryClient = useQueryClient()
  const { guardTabClose, tabCloseDialog } = useTabCloseGuard(orgSlug, workspace.id)

  const browserScope =
    visibility === 'private'
      ? queryKeys.orgWorkspacePrivateFileBrowserScope(orgSlug, workspace.id)
      : queryKeys.orgWorkspaceSharedFileBrowserScope(orgSlug, workspace.id)
  const recentScope =
    visibility === 'private'
      ? queryKeys.orgWorkspacePrivateRecentFilesScope(orgSlug, workspace.id)
      : queryKeys.orgWorkspaceSharedRecentFilesScope(orgSlug, workspace.id)

  function invalidateFileLists() {
    void queryClient.invalidateQueries({ queryKey: browserScope })
    void queryClient.invalidateQueries({ queryKey: recentScope })
  }

  const deleteFile = useMutation({
    mutationFn: (nodeId: number) => deletePrivateWorkspaceFile(orgSlug, workspace.id, nodeId),
    onSuccess: (_, nodeId) => {
      void queryClient.invalidateQueries({
        queryKey: queryKeys.orgWorkspacePrivateFileBrowserScope(orgSlug, workspace.id),
      })
      closeTab(`file:${nodeId}`)
    },
    onError: () => toast.error('Failed to delete file.'),
  })

  const renameFile = useMutation({
    mutationFn: ({ nodeId, name }: { nodeId: number; name: string }) =>
      visibility === 'private'
        ? renamePrivateWorkspaceFile(orgSlug, workspace.id, nodeId, name)
        : renameSharedWorkspaceFile(orgSlug, workspace.id, nodeId, name),
    onSuccess: (file) => {
      invalidateFileLists()
      renameTabByFileId(file.id, file.name)
    },
    onError: (err) => {
      if (!(err instanceof ApiError && err.fieldErrors?.name)) {
        toast.error('Failed to rename.')
      }
    },
  })

  const duplicateFile = useMutation({
    mutationFn: ({ nodeId, name }: { nodeId: number; name: string }) =>
      duplicatePrivateWorkspaceFile(orgSlug, workspace.id, nodeId, name),
    onSuccess: () => {
      invalidateFileLists()
    },
    onError: (err) => {
      if (!(err instanceof ApiError && err.fieldErrors?.name)) {
        toast.error('Failed to duplicate.')
      }
    },
  })

  /** Deletes a file and closes its tab. When that closes the last way to an open
   *  transaction, `tabCloseDialog` asks first, and Cancel keeps the file. */
  function requestDelete(nodeId: number) {
    guardTabClose([`file:${nodeId}`], () => deleteFile.mutate(nodeId))
  }

  function open(file: WorkspaceFile) {
    openTab(newFileTab(file, workspace))
  }

  function openToSide(file: WorkspaceFile) {
    openTabToSide(newFileTab(file, workspace))
  }

  async function saveAs(file: WorkspaceFile) {
    try {
      const { text } = await getPrivateWorkspaceFileContent(orgSlug, workspace.id, file.id)
      await saveTextAsWithPicker(file.name, text)
    } catch {
      toast.error('Failed to save file.')
    }
  }

  function refresh() {
    const queryKey =
      visibility === 'private'
        ? queryKeys.orgWorkspacePrivateFileBrowserScope(orgSlug, workspace.id)
        : queryKeys.orgWorkspaceSharedFileBrowserScope(orgSlug, workspace.id)
    void queryClient.invalidateQueries({ queryKey })
  }

  return {
    activeFileId,
    deleteFile,
    requestDelete,
    tabCloseDialog,
    renameFile,
    duplicateFile,
    open,
    openToSide,
    refresh,
    saveAs,
  }
}
