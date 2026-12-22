import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { server } from '#/test/server'
import { updateOrgMemberRole, updateOrgRole, updateOrgTeam } from './organization'
import {
  updateConnection,
  updateOrgWorkspace,
  updateWorkspaceEnvironment,
  updateWorkspaceRole,
} from './workspace'

const record = { id: 7, name: 'Renamed' }
const pendingOnly = { session_revocation: { status: 'pending' } }
const role = { name: 'Renamed', description: '', permissions: [] }

function answerPatch(path: string, body: object | null, status: number) {
  server.use(
    http.patch(path, () =>
      body ? HttpResponse.json(body, { status }) : new HttpResponse(null, { status }),
    ),
  )
}

describe('updates that can end database sessions', () => {
  it.each([
    ['member role', '/api/v1/orgs/acme/members/7', () => updateOrgMemberRole('acme', 7, 'Owner')],
    ['organization role', '/api/v1/orgs/acme/roles/7', () => updateOrgRole('acme', 7, role)],
    [
      'workspace role',
      '/api/v1/orgs/acme/workspaces/3/roles/7',
      () => updateWorkspaceRole('acme', 3, 7, role),
    ],
    [
      'connection',
      '/api/v1/orgs/acme/workspaces/3/connections/7',
      () => updateConnection('acme', 3, 7, { expected_version: 'version-1' }),
    ],
  ])('returns the record and whether sessions are pending: %s', async (_name, path, update) => {
    answerPatch(path, record, 200)
    expect(await update()).toEqual({ record, sessionsPending: false })
    answerPatch(path, record, 202)
    expect(await update()).toEqual({ record, sessionsPending: true })
    answerPatch(path, null, 204)
    expect(await update()).toEqual({ record: undefined, sessionsPending: false })
    answerPatch(path, pendingOnly, 202)
    expect(await update()).toEqual({ record: undefined, sessionsPending: true })
  })
})

describe('other updates', () => {
  it.each([
    [
      'team',
      '/api/v1/orgs/acme/teams/core',
      () => updateOrgTeam('acme', 'core', { name: 'Renamed' }),
    ],
    [
      'workspace',
      '/api/v1/orgs/acme/workspaces/3',
      () => updateOrgWorkspace('acme', 3, { name: 'Renamed', description: '' }),
    ],
    [
      'environment',
      '/api/v1/orgs/acme/workspaces/3/environments/2',
      () => updateWorkspaceEnvironment('acme', 3, 2, { name: 'Renamed', description: '' }),
    ],
  ])('return the record, or nothing when it cannot be read: %s', async (_name, path, update) => {
    answerPatch(path, record, 200)
    expect(await update()).toEqual(record)
    answerPatch(path, null, 204)
    expect(await update()).toBeUndefined()
  })
})
