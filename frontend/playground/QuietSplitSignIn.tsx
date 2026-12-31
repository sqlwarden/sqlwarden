import { ThemeSelector } from '#/components/auth/ThemeSelector'
import { useBrand } from '#/lib/brand/brand'
import { cn } from '#/lib/utils'
import { Backdrop, type BackdropName } from './Backdrop'
import { quietLook } from './QuietSignIn'
import { useSignIn, type SignInProps } from './signInFlow'
import { SignInSteps, signInTitle } from './SignInParts'

export const formSides = ['Left', 'Right'] as const
export type FormSide = (typeof formSides)[number]
export type SplitProps = SignInProps & { side?: FormSide; backdrop?: BackdropName }

/** Quiet productivity with a calm panel beside the form, which stays the strongest thing here. */
export function QuietSplitSignIn({ side = 'Left', backdrop = 'Silk', ...props }: SplitProps) {
  const brand = useBrand()
  const flow = useSignIn(props)
  const right = side === 'Right'
  return (
    <main className="grid min-h-full bg-card lg:grid-cols-2">
      {/* First for keyboards and screen readers on either side. */}
      <div className={cn('quiet-form flex flex-col px-6 sm:px-10', right && 'lg:order-2')}>
        <header className="flex h-20 shrink-0 items-center justify-between gap-4">
          <brand.LogoLockup size={24} className="text-foreground" />
          <ThemeSelector />
        </header>
        <div className="m-auto w-full max-w-[22rem] pt-6 pb-20">
          <h1 className="font-heading text-[1.75rem] leading-tight font-semibold tracking-tight">
            {signInTitle(flow)}
          </h1>
          <SignInSteps flow={flow} look={quietLook} />
        </div>
      </div>
      <aside
        className={cn(
          'relative hidden overflow-hidden border-foreground/10 lg:block',
          right ? 'border-r' : 'border-l',
        )}
      >
        <Backdrop key={backdrop} name={backdrop} />
        <p className="relative p-10 font-heading text-[clamp(2.75rem,3.9vw,4rem)] leading-[1.02] font-bold tracking-[-0.04em] text-foreground xl:p-14">
          Database access <br />
          for teams <br />
          and agents
        </p>
      </aside>
    </main>
  )
}
