import { useState } from 'react'
import { organizations } from './sampleData'

export const instanceSizes = ['Several', 'One'] as const
export type InstanceSize = (typeof instanceSizes)[number]

export const signInMethods = [
  'OIDC and password',
  'OIDC only',
  'OIDC and SAML',
  'Password only',
] as const
export type SignInMethods = (typeof signInMethods)[number]

export const remembered = ['Nothing', organizations[0].name] as const
export type Remembered = (typeof remembered)[number]

const providers: Record<SignInMethods, string[]> = {
  'OIDC and password': ['OIDC'],
  'OIDC only': ['OIDC'],
  'OIDC and SAML': ['OIDC', 'SAML'],
  'Password only': [],
}

export type SignInProps = {
  size: InstanceSize
  methods: SignInMethods
  /** The organization this browser signed in to last. */
  last: Remembered
  /** Set when a link to one organization was opened. */
  organization?: string
}

export function shortName(name: string) {
  return name.toLowerCase().replace(/[^a-z0-9]+/g, '-')
}

/** Accepts the short name, or a whole sign-in link that someone pasted. */
export function findOrganization(text: string) {
  const wanted = text.trim().toLowerCase().replace(/\/+$/, '').split('/').pop()
  return organizations.find((o) => shortName(o.name) === wanted)
}

/**
 * Nobody is asked how they want to sign in. When the organization is known, from a
 * link, this browser, or because there is only one, its own way in is shown. A
 * plain email and password form covers everyone else.
 */
export function useSignIn({ size, methods, last, organization: linked }: SignInProps) {
  const only = size === 'One' ? organizations[0].name : undefined
  const [organization, setOrganization] = useState(
    linked ?? only ?? (last === 'Nothing' ? undefined : last),
  )
  const [detour, setDetour] = useState<'password' | 'find' | 'trouble' | null>(null)
  const [opening, setOpening] = useState<string | null>(null)
  const offered = organization ? providers[methods] : []

  function enter(name: string | undefined) {
    setOrganization(name)
    setDetour(null)
  }
  return {
    organization,
    providers: offered,
    step: opening ? 'opening' : (detour ?? (offered.length > 0 ? 'providers' : 'password')),
    /** The provider someone was sent to. */
    opening,
    open: setOpening,
    cancel: () => setOpening(null),
    show: setDetour,
    /** Null on a first screen, which has nothing to go back to. */
    back: detour ? () => setDetour(null) : null,
    enter,
    /** Null when the instance has no other organization to go to. */
    leave: organization && !only ? () => enter(undefined) : null,
    passwordAllowed: methods !== 'OIDC only',
  } as const
}
export type SignInFlow = ReturnType<typeof useSignIn>
