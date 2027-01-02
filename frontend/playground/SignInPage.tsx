import { useState, type ReactNode } from 'react'
import type { AuthFrame, AuthFrameProps } from './authFrame'
import { blank, hostLine, identifier, keyword, quoted } from './queryParts'
import { useSignIn, type SignInFlow, type SignInProps } from './signInFlow'
import { SignInSteps, signInTitle, type Typed } from './SignInParts'

/** The statement so far. Muted parts are still to be filled in. */
function statement({ step, organization, providers, opening }: SignInFlow, typed: Typed) {
  const where = organization ?? typed.organization
  const lines: ReactNode[] = [
    hostLine(),
    <>
      {keyword('SIGN IN TO')} {where ? identifier(where) : blank('sqlwarden')}
    </>,
  ]
  if (opening)
    lines.push(
      <>
        {keyword('  WITH')} {opening.toLowerCase()};
      </>,
    )
  else if (step === 'providers')
    lines.push(
      <>
        {keyword('  WITH')} {blank(providers.join(' | ').toLowerCase())};
      </>,
    )
  else if (step === 'find')
    lines.push(
      <>
        {keyword('  WITH')} {blank('single_sign_on')};
      </>,
    )
  else
    lines.push(
      <>
        {keyword('  AS')} {typed.email ? quoted(typed.email) : blank("'you'")}
      </>,
      <>
        {keyword('  WITH')} {typed.hasPassword ? 'password' : blank('password')};
      </>,
    )
  return lines
}

/** Signing in to the instance, or to one organization, in any of the designs. */
export function SignInPage({
  frame: Frame,
  side,
  backdrop,
  ...props
}: SignInProps & Pick<AuthFrameProps, 'side' | 'backdrop'> & { frame: AuthFrame }) {
  const flow = useSignIn(props)
  const [typed, setTyped] = useState<Typed>({})
  return (
    <Frame
      side={side}
      backdrop={backdrop}
      title={signInTitle(flow)}
      form={(look) => <SignInSteps flow={flow} look={look} onType={setTyped} />}
      query={{
        file: 'sign-in.sql',
        lines: statement(flow, typed),
        status: flow.opening ? 'Waiting for ' + flow.opening : 'Not signed in',
        waiting: Boolean(flow.opening),
      }}
    />
  )
}
