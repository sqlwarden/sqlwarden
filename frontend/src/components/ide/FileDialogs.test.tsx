import { QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { describe, expect, it, vi } from 'vitest'
import type { WorkspaceFile } from '#/lib/api/types'
import { createTestQueryClient } from '#/test/render'
import { server } from '#/test/server'
import { CreateItemDialog } from './CreateItemDialog'
import { duplicateFileName, FileNameDialog } from './FileNameDialog'
import { SaveAsDialog } from './SaveAsDialog'
import type { EditorTab } from './useIdeStore'

function file(id: number, name: string, objectType: 'file' | 'folder' = 'file'): WorkspaceFile {
  return {
    id,
    workspace_id: 3,
    visibility: 'private',
    owner_account_id: 1,
    object_type: objectType,
    name,
    created_by: 1,
    updated_by: 1,
    created_at: '',
    updated_at: '',
  }
}

function provider(children: React.ReactNode) {
  return <QueryClientProvider client={createTestQueryClient()}>{children}</QueryClientProvider>
}

/** Waits for the dialog to preselect the stem shortly after it opens; typing before that is overwritten. */
async function findPreselectedName(stem: string) {
  const input = screen.getByLabelText<HTMLInputElement>('Name')
  await waitFor(() => expect([input.selectionStart, input.selectionEnd]).toEqual([0, stem.length]))
  return input
}

describe('workspace file dialogs', () => {
  it('builds predictable duplicate names', () => {
    expect(duplicateFileName('query.sql')).toBe('query copy.sql')
    expect(duplicateFileName('README')).toBe('README copy')
    expect(duplicateFileName('.env')).toBe('.env copy')
  })

  it('submits trimmed duplicate names and reports local validation', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn()
    render(
      <FileNameDialog
        open
        onOpenChange={vi.fn()}
        objectType="file"
        currentName="report.sql"
        pending={false}
        fieldError={null}
        onClearError={vi.fn()}
        onSubmit={onSubmit}
      />,
    )

    expect(screen.getByRole('heading', { name: 'Duplicate file' })).toBeInTheDocument()
    const input = await findPreselectedName('report copy')
    await user.clear(input)
    expect(screen.getByText('Name is required.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Duplicate' })).toBeDisabled()
    await user.type(input, '  renamed.sql  ')
    await user.click(screen.getByRole('button', { name: 'Duplicate' }))
    expect(onSubmit).toHaveBeenCalledWith('renamed.sql')
  })

  it('prefills duplicate names, selects the stem, and cannot close while pending', async () => {
    const onOpenChange = vi.fn()
    const { rerender } = render(
      <FileNameDialog
        open
        onOpenChange={onOpenChange}
        objectType="file"
        currentName="report.sql"
        pending={false}
        fieldError="Already exists."
        onClearError={vi.fn()}
        onSubmit={vi.fn()}
      />,
    )
    expect(await findPreselectedName('report copy')).toHaveValue('report copy.sql')
    expect(screen.getByText('Already exists.')).toBeInTheDocument()

    rerender(
      <FileNameDialog
        open
        onOpenChange={onOpenChange}
        objectType="file"
        currentName="report.sql"
        pending
        fieldError={null}
        onClearError={vi.fn()}
        onSubmit={vi.fn()}
      />,
    )
    await userEvent.keyboard('{Escape}')
    expect(onOpenChange).not.toHaveBeenCalledWith(false)
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
  })

  it('creates a file, initializes its content, and returns the created item', async () => {
    const user = userEvent.setup()
    const onSuccess = vi.fn()
    const onOpenChange = vi.fn()
    let createBody: unknown
    let initialized = false
    server.use(
      http.post('/api/v1/orgs/acme/workspaces/3/files/private', async ({ request }) => {
        createBody = await request.json()
        return HttpResponse.json(file(7, 'report.sql'), { status: 201 })
      }),
      http.put('/api/v1/orgs/acme/workspaces/3/files/private/7/content', () => {
        initialized = true
        return new HttpResponse(null, { headers: { ETag: '"v1"' } })
      }),
    )
    render(
      provider(
        <CreateItemDialog
          open
          onOpenChange={onOpenChange}
          kind="file"
          parentId={9}
          orgSlug="acme"
          workspaceId={3}
          onSuccess={onSuccess}
        />,
      ),
    )

    const input = await findPreselectedName('untitled')
    await user.clear(input)
    await user.type(input, 'report')
    await user.click(screen.getByRole('button', { name: 'Create' }))

    await waitFor(() => expect(onSuccess).toHaveBeenCalledWith(expect.objectContaining({ id: 7 })))
    expect(createBody).toEqual(
      expect.objectContaining({ name: 'report.sql', object_type: 'file', parent_id: 9 }),
    )
    expect(initialized).toBe(true)
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('creates folders without a content request', async () => {
    const user = userEvent.setup()
    const onSuccess = vi.fn()
    let contentRequests = 0
    server.use(
      http.post('/api/v1/orgs/acme/workspaces/3/files/private', () =>
        HttpResponse.json(file(8, 'Queries', 'folder'), { status: 201 }),
      ),
      http.put('/api/v1/orgs/acme/workspaces/3/files/private/8/content', () => {
        contentRequests += 1
        return new HttpResponse(null)
      }),
    )
    render(
      provider(
        <CreateItemDialog
          open
          onOpenChange={vi.fn()}
          kind="folder"
          parentId={null}
          orgSlug="acme"
          workspaceId={3}
          onSuccess={onSuccess}
        />,
      ),
    )

    // The empty field has no preselection to wait for, so set the name in one step.
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Queries' } })
    await user.click(screen.getByRole('button', { name: 'Create' }))

    await waitFor(() => expect(onSuccess).toHaveBeenCalled())
    expect(contentRequests).toBe(0)
  })

  it('saves editor content into a selected workspace folder', async () => {
    const user = userEvent.setup()
    const onSuccess = vi.fn()
    const folder = file(9, 'Reports', 'folder')
    let createBody: unknown
    let savedContent = ''
    server.use(
      http.get('/api/v1/orgs/acme/workspaces/3/files/private/browser', () =>
        HttpResponse.json({ file: null, path: [], children: [folder] }),
      ),
      http.post('/api/v1/orgs/acme/workspaces/3/files/private', async ({ request }) => {
        createBody = await request.json()
        return HttpResponse.json(file(10, 'daily.sql'), { status: 201 })
      }),
      http.put('/api/v1/orgs/acme/workspaces/3/files/private/10/content', async ({ request }) => {
        savedContent = await request.text()
        return new HttpResponse(null, { headers: { ETag: '"etag-10"' } })
      }),
    )
    const tab: EditorTab = {
      id: 'scratch:1',
      workspaceId: 3,
      title: 'Console',
      kind: 'scratch',
      content: 'select 42',
    }
    render(
      provider(
        <SaveAsDialog
          open
          onOpenChange={vi.fn()}
          tab={tab}
          orgSlug="acme"
          workspaceId={3}
          onSuccess={onSuccess}
        />,
      ),
    )

    await user.click(await screen.findByRole('button', { name: /Reports/ }))
    const input = await findPreselectedName('untitled')
    await user.clear(input)
    await user.type(input, 'daily')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() =>
      expect(onSuccess).toHaveBeenCalledWith(expect.objectContaining({ id: 10 }), 'etag-10'),
    )
    expect(createBody).toEqual(expect.objectContaining({ name: 'daily.sql', parent_id: 9 }))
    expect(savedContent).toBe('select 42')
  })
})
