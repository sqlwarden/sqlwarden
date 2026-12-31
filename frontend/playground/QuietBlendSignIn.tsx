import type { ReactNode } from 'react'
import { ThemeSelector } from '#/components/auth/ThemeSelector'
import { useBrand } from '#/lib/brand/brand'
import { cn } from '#/lib/utils'
import { Backdrop } from './Backdrop'
import { quietLook } from './QuietSignIn'
import type { SplitProps } from './QuietSplitSignIn'
import { useSignIn, type SignInFlow } from './signInFlow'
import { SignInSteps, signInTitle } from './SignInParts'

/** The logo above, then the form and the headline centered on the same line. */
function Page({ right, form }: { right: boolean; form: ReactNode }) {
  const brand = useBrand()
  return (
    <div className="quiet-form relative flex flex-col px-6 sm:px-10">
      <header className="flex h-20 shrink-0 items-center justify-between gap-4">
        <brand.LogoLockup size={24} className="text-foreground" />
        <ThemeSelector />
      </header>
      <div className="grid flex-1 items-center gap-10 pt-4 pb-20 lg:grid-cols-2">
        {/* First for keyboards and screen readers on either side. */}
        <div className={cn('flex justify-center', right && 'lg:order-2')}>{form}</div>
        <p className="hidden justify-self-center font-heading text-[clamp(2.75rem,3.9vw,4rem)] leading-[1.02] font-bold tracking-[-0.04em] text-foreground lg:block">
          Database access <br />
          for teams <br />
          and agents
        </p>
      </div>
    </div>
  )
}

function Form({ flow }: { flow: SignInFlow }) {
  return (
    <>
      <h1 className="font-heading text-[1.75rem] leading-tight font-semibold tracking-tight">
        {signInTitle(flow)}
      </h1>
      <SignInSteps flow={flow} look={quietLook} />
    </>
  )
}

/** One surface: the picture is strongest at the far side and gone before it reaches the form. */
export function QuietFadeSignIn({ side = 'Left', backdrop = 'Silk', ...props }: SplitProps) {
  const flow = useSignIn(props)
  const right = side === 'Right'
  return (
    <main className="fade-ground relative grid min-h-full overflow-hidden">
      <div
        className={cn(
          'absolute inset-y-0 hidden w-[72%] lg:block',
          right ? 'fade-to-right left-0' : 'fade-to-left right-0',
        )}
      >
        <Backdrop key={backdrop} name={backdrop} />
      </div>
      <Page
        right={right}
        form={
          <div className="w-full max-w-[22rem]">
            <Form flow={flow} />
          </div>
        }
      />
    </main>
  )
}

/** The picture behind everything, with the form on a card. */
export function QuietCardSignIn({ side = 'Left', backdrop = 'Silk', ...props }: SplitProps) {
  const flow = useSignIn(props)
  return (
    <main className="relative grid min-h-full overflow-hidden">
      <Backdrop key={backdrop} name={backdrop} />
      <Page
        right={side === 'Right'}
        form={
          <div className="w-full max-w-[27rem] rounded-3xl bg-card p-6 shadow-2xl shadow-black/15 ring-1 ring-foreground/5 sm:p-10">
            <Form flow={flow} />
          </div>
        }
      />
    </main>
  )
}
