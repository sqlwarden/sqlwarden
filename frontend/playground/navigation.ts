import type { AppIcon } from '#/lib/icons'
import type { Organization } from './sampleData'

/** A page below a page, such as Roles / New role. */
export type SubPage = {
  label: string
  role?: string
  copyOf?: string
  /** On the organization’s Roles page: a role that every workspace can use. */
  shared?: boolean
}
/** What a page shows first. `who` and `connection` open the details of that one. */
export type PageFilter = {
  role?: string
  at?: string
  environment?: string
  who?: string
  connection?: number
}
export type PageExtra = { sub?: SubPage; filter?: PageFilter }
export type Place = { workspace: string | null; page: string } & PageExtra
export type Destination = Place & { label: string; icon: AppIcon; planned?: boolean }
export type Go = (page: string, workspace?: string | null, extra?: PageExtra) => void
export type Section = [title: string, items: Destination[]]
export type Navigation = { primary: Destination[]; groups: Section[] }

/** A whole look for the product: its sidebar, its sign-in page, and later the rest. */
export const designSystems = [
  'Current',
  'Quiet productivity',
  'Quiet accent',
  'Developer infrastructure',
  'Professional workstation',
] as const
export type DesignSystem = (typeof designSystems)[number]

/** Quiet accent is Quiet productivity with the tinted selection of Developer infrastructure. */
export function isQuiet(style: DesignSystem) {
  return style === 'Quiet productivity' || style === 'Quiet accent'
}

export const workspaceNavs = ['Switch', 'Expand in place'] as const
export type WorkspaceNav = (typeof workspaceNavs)[number]

function to(label: string, icon: AppIcon, planned = false, workspace: string | null = null) {
  return { label, icon, planned, workspace, page: label }
}

export const home = to('Home', 'home-04')
export const all = to('Workspaces', 'briefcase-01')
export const account = to('Account settings', 'settings-05')

export function isAt(place: Place, target: Place) {
  return place.page === target.page && place.workspace === target.workspace
}

export function organizationNav(style: DesignSystem): Navigation {
  if (style === 'Current') {
    return {
      primary: [home, all],
      groups: [
        [
          'Access control',
          [
            to('Members', 'user-02'),
            { ...to('Role assignments', 'user-shield-01'), label: 'Role assignments' },
          ],
        ],
        ['Settings', [to('General', 'settings-02')]],
      ],
    }
  }
  return {
    primary: [home, all, to('Audit logs', 'history', true)],
    groups: [
      [
        'Access',
        [
          to('Members', 'user-02'),
          to('Teams', 'user-group'),
          to('Role assignments', 'user-shield-01'),
          to('Roles', 'shield-user'),
        ],
      ],
      [
        'Settings',
        [
          to('General', 'settings-02'),
          to('Data & security', 'file-01'),
          to('Identity providers', 'user-lock-02', true),
          to('Vault', 'database', true),
        ],
      ],
    ],
  }
}

export function workspaceNav(style: DesignSystem, workspace: string): Navigation {
  const at = (label: string, icon: AppIcon) => to(label, icon, false, workspace)
  const overview = at('Overview', 'home-04')
  const editor = at('SQL editor', 'terminal')
  const connections = at('Connections', 'database')
  const environments = at('Environments', 'server-stack-01')
  const members = at('Members', 'user-02')
  const assignments = at('Role assignments', 'user-shield-01')
  const general = at('General', 'settings-02')
  if (style === 'Current') {
    return {
      primary: [overview, editor, environments, connections],
      groups: [
        ['Access control', [members, { ...assignments, label: 'Role assignments' }]],
        ['Settings', [general]],
      ],
    }
  }
  return {
    primary: [overview, editor],
    groups: [
      ['Databases', [connections, environments, at('Database sessions', 'computer-terminal')]],
      ['Access', [members, at('Teams', 'user-group'), assignments, at('Roles', 'shield-user')]],
      ['Settings', [general]],
    ],
  }
}

export function workspaceLinks(org: Organization): Destination[] {
  return org.workspaces.map((w) => ({
    label: w.name,
    icon: 'briefcase-01',
    workspace: w.name,
    page: 'Overview',
  }))
}
