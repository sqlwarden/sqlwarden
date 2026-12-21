import { describe, expect, it } from 'vitest'
import {
  canEditConnectionDetails,
  missingRequiredPermissions,
  permissionDefinitionMap,
} from './permissions'

describe('canEditConnectionDetails', () => {
  it('needs both conn:read and conn:update', () => {
    expect(canEditConnectionDetails(['conn:update'])).toBe(false)
    expect(canEditConnectionDetails(['conn:read'])).toBe(false)
    expect(canEditConnectionDetails(['conn:read', 'conn:update'])).toBe(true)
    expect(canEditConnectionDetails(undefined)).toBe(false)
  })
})

describe('missingRequiredPermissions', () => {
  const definitions = permissionDefinitionMap([
    { key: 'conn:read', label: 'Read', description: '', group: 'Connection' },
    {
      key: 'conn:delete',
      label: 'Delete',
      description: '',
      group: 'Connection',
      requires: ['conn:read'],
    },
  ])

  it('reports required permissions the selection lacks', () => {
    expect(missingRequiredPermissions(['conn:delete'], definitions)).toEqual(
      new Map([['conn:delete', ['conn:read']]]),
    )
    expect(missingRequiredPermissions(['conn:delete', 'conn:read'], definitions).size).toBe(0)
    expect(missingRequiredPermissions(['unknown'], definitions).size).toBe(0)
  })
})
