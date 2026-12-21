import { toast } from 'sonner'

const active = new Map<number, () => void>()

export function registerActiveDownload(connectionId: number, cancel: () => void): () => void {
  active.set(connectionId, cancel)
  return () => {
    if (active.get(connectionId) === cancel) active.delete(connectionId)
  }
}

export function getActiveDownloadCancel(connectionId: number): (() => void) | undefined {
  return active.get(connectionId)
}

export function notifyIfDownloadActive(connectionId: number | undefined): void {
  if (connectionId === undefined) return
  const cancel = active.get(connectionId)
  if (!cancel) return
  toast.info(
    'An export download is running on this connection. This will start when the download finishes.',
    {
      id: `active-download-${connectionId}`,
      action: { label: 'Cancel download', onClick: cancel },
    },
  )
}
