import type { ComponentType, ReactNode } from 'react'
import type { BackdropName } from './Backdrop'
import type { Look } from './SignInParts'

export const formSides = ['Left', 'Right'] as const
export type FormSide = (typeof formSides)[number]

/** What a page before the app puts into a design: signing in, or setting up. */
export type AuthFrameProps = {
  title: string
  form: (look: Look) => ReactNode
  /** The same thing as a query, for the design that shows one. */
  query: { file: string; lines: ReactNode[]; status: string; waiting?: boolean }
  side?: FormSide
  backdrop?: BackdropName
}
export type AuthFrame = ComponentType<AuthFrameProps>
