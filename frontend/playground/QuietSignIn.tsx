import { ThemeSelector } from '#/components/auth/ThemeSelector'
import { BrandMark } from '#/lib/brand/BrandMark'
import { useSignIn, type SignInProps } from './signInFlow'
import { SignInSteps, signInTitle } from './SignInParts'

const look = { input: 'quiet-field', button: 'h-11 rounded-xl' }

/** Quiet productivity: one column on an empty page, after Linear and Vercel. */
export function QuietSignIn(props: SignInProps) {
  const flow = useSignIn(props)
  return (
    <main className="quiet-surface flex min-h-full flex-col px-6 py-6">
      <div className="flex justify-end">
        <ThemeSelector />
      </div>
      <div className="m-auto w-full max-w-[22rem] py-10">
        <BrandMark size={34} />
        <h1 className="mt-7 font-heading text-[1.75rem] leading-tight font-semibold tracking-tight">
          {signInTitle(flow)}
        </h1>
        <SignInSteps flow={flow} look={look} />
      </div>
    </main>
  )
}
