import { ThemeSelector } from '#/components/auth/ThemeSelector'
import { useBrand } from '#/lib/brand/brand'
import { cn } from '#/lib/utils'
import { Ribbon, type RibbonFall } from './Ribbon'
import { useSignIn, type SignInProps } from './signInFlow'
import { SignInSteps, signInTitle } from './SignInParts'

const look = {
  input: 'h-11 rounded-md bg-transparent px-3 text-base md:text-base',
  button: 'h-11 rounded-md text-base',
}

/** Laid out like Stripe’s sign-in page: one card in front of a ribbon. */
function RibbonPage({ falls, ...props }: SignInProps & { falls: RibbonFall }) {
  const brand = useBrand()
  const flow = useSignIn(props)
  return (
    <main className="relative isolate flex min-h-full flex-col overflow-hidden bg-card dark:bg-background">
      <Ribbon
        falls={falls}
        className={cn('absolute inset-0 -z-10 size-full', falls === 'left' && 'clear-of-logo')}
      />
      <header className="flex h-[4.75rem] items-center justify-between gap-4 px-6 sm:px-10">
        <brand.LogoLockup size={26} className="text-foreground" />
        <ThemeSelector />
      </header>
      <div className="flex flex-1 items-center justify-center px-4 py-12">
        <div className="w-full max-w-[33.75rem] rounded-xl bg-card shadow-[0_15px_35px_rgb(0_0_0/12%),0_5px_15px_rgb(0_0_0/8%)] ring-1 ring-foreground/5 dark:shadow-[0_20px_50px_rgb(0_0_0/40%)] dark:ring-white/8">
          <div className="px-5 pt-10 pb-10 sm:px-14 sm:pt-12">
            <h1 className="font-heading text-2xl leading-tight font-medium tracking-tight">
              {signInTitle(flow)}
            </h1>
            <SignInSteps flow={flow} look={look} />
          </div>
        </div>
      </div>
    </main>
  )
}

export function RibbonRightSignIn(props: SignInProps) {
  return <RibbonPage {...props} falls="right" />
}

export function RibbonLeftSignIn(props: SignInProps) {
  return <RibbonPage {...props} falls="left" />
}
