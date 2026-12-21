import { beforeEach, describe, expect, it, vi } from 'vitest'
import { toast } from 'sonner'
import {
  getActiveDownloadCancel,
  notifyIfDownloadActive,
  registerActiveDownload,
} from './activeDownloads'

vi.mock('sonner', () => ({ toast: { info: vi.fn() } }))

describe('activeDownloads', () => {
  beforeEach(() => {
    vi.mocked(toast.info).mockReset()
  })

  it('exposes the cancel function until unregistered', () => {
    const cancel = vi.fn()
    const unregister = registerActiveDownload(7, cancel)

    getActiveDownloadCancel(7)?.()
    expect(cancel).toHaveBeenCalledTimes(1)

    unregister()
    expect(getActiveDownloadCancel(7)).toBeUndefined()
  })

  it('does not drop a newer registration when a stale one unregisters', () => {
    const first = registerActiveDownload(7, vi.fn())
    const second = vi.fn()
    const unregisterSecond = registerActiveDownload(7, second)

    first()
    expect(getActiveDownloadCancel(7)).toBe(second)
    unregisterSecond()
  })

  it('toasts with a cancel action only for connections with an active download', () => {
    const cancel = vi.fn()
    const unregister = registerActiveDownload(7, cancel)

    notifyIfDownloadActive(8)
    notifyIfDownloadActive(undefined)
    expect(toast.info).not.toHaveBeenCalled()

    notifyIfDownloadActive(7)
    expect(toast.info).toHaveBeenCalledTimes(1)
    const [message, options] = vi.mocked(toast.info).mock.calls[0]
    expect(message).toBe(
      'An export download is running on this connection. This will start when the download finishes.',
    )
    const action = options?.action as { label: string; onClick: () => void }
    expect(action.label).toBe('Cancel download')
    action.onClick()
    expect(cancel).toHaveBeenCalledTimes(1)

    unregister()
    notifyIfDownloadActive(7)
    expect(toast.info).toHaveBeenCalledTimes(1)
  })
})
