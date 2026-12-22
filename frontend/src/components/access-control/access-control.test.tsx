// @vitest-environment jsdom

import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { PermissionDefinition, PolicyBinding } from '#/lib/api/types'
import { Table, TableBody } from '#/components/ui/table'
import { PermissionPicker, groupPermissionDetails } from './PermissionPicker'
import {
  PoliciesTableSkeleton,
  PolicySubjectCell,
  policySubjectDisplayName,
} from './PolicyTablePrimitives'
const permissionDetails: PermissionDefinition[] = [
  {
    key: 'org:read',
    label: 'Read organization',
    description: 'View organization details',
    group: 'Organization',
  },
  {
    key: 'policy:modify',
    label: 'Manage roles and role assignments',
    description: 'Create roles and assign them',
    group: 'Roles and role assignments',
  },
]

describe('PermissionPicker', () => {
  it('groups permissions in catalog order', () => {
    expect(groupPermissionDetails(permissionDetails)).toEqual([
      { name: 'Organization', permissions: [permissionDetails[0]] },
      { name: 'Roles and role assignments', permissions: [permissionDetails[1]] },
    ])
  })

  it('filters by permission metadata and reports selection', () => {
    const onPermissionChecked = vi.fn()
    render(
      <PermissionPicker
        description="Choose permissions"
        idPrefix="test"
        selectedPermissions={new Set()}
        permissionDetails={permissionDetails}
        permissionDefinitions={new Map(permissionDetails.map((item) => [item.key, item]))}
        disabled={false}
        onPermissionChecked={onPermissionChecked}
      />,
    )

    fireEvent.change(screen.getByPlaceholderText('Filter permissions…'), {
      target: { value: 'assign them' },
    })
    expect(screen.queryByText('Read organization')).toBeNull()
    fireEvent.click(screen.getByText('Manage roles and role assignments'))
    expect(onPermissionChecked).toHaveBeenCalledWith('policy:modify', true)
  })

  it('warns when a selected permission lacks a permission it requires', () => {
    const details = [
      { key: 'conn:read', label: 'View connections', description: '', group: 'Connection' },
      {
        key: 'conn:update',
        label: 'Manage connections',
        description: '',
        group: 'Connection',
        requires: ['conn:read'],
      },
    ]
    const definitions = new Map(details.map((item) => [item.key, item]))
    const props = {
      description: 'Choose permissions',
      idPrefix: 'test',
      permissionDetails: details,
      permissionDefinitions: definitions,
      disabled: false,
      onPermissionChecked: vi.fn(),
    }
    const { rerender } = render(
      <PermissionPicker {...props} selectedPermissions={new Set(['conn:update'])} />,
    )
    expect(screen.getByText(/Manage connections needs View connections/)).toBeTruthy()

    rerender(
      <PermissionPicker {...props} selectedPermissions={new Set(['conn:update', 'conn:read'])} />,
    )
    expect(screen.queryByText(/needs View connections/)).toBeNull()
  })
})

const policyBinding: PolicyBinding = {
  binding_kind: 'role',
  binding_id: 1,
  subject_id: 2,
  subject_type: 'org_members',
  subject_name: '',
  resource_id: 3,
  resource_type: 'org',
  resource_name: 'Acme',
  role_id: 4,
  role_name: 'Baseline Access',
  created_at: '2026-01-01T00:00:00Z',
}

describe('policy table primitives', () => {
  it('uses route-specific labels for aggregate subjects', () => {
    expect(policySubjectDisplayName(policyBinding)).toBe('All members')
    expect(
      policySubjectDisplayName(policyBinding, { org_members: 'All organization members' }),
    ).toBe('All organization members')

    render(
      <PolicySubjectCell binding={policyBinding} labels={{ org_members: 'All Acme members' }} />,
    )
    expect(screen.getAllByText('All Acme members')).toHaveLength(2)
  })

  it('adds a resource placeholder only for workspace policy tables', () => {
    const { rerender } = render(
      <Table>
        <TableBody>
          <PoliciesTableSkeleton canModify={false} />
        </TableBody>
      </Table>,
    )
    expect(document.querySelectorAll('tbody tr')[0]?.children).toHaveLength(3)

    rerender(
      <Table>
        <TableBody>
          <PoliciesTableSkeleton canModify showResource />
        </TableBody>
      </Table>,
    )
    expect(document.querySelectorAll('tbody tr')[0]?.children).toHaveLength(5)
  })
})
