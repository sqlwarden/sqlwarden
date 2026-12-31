import { useState, type ReactNode } from 'react'
import { ThemeSelector } from '#/components/auth/ThemeSelector'
import { useBrand } from '#/lib/brand/brand'
import { Icon } from '#/lib/icons'
import { cn } from '#/lib/utils'
import { shortName, useSignIn, type SignInFlow, type SignInProps } from './signInFlow'
import { SignInSteps, signInTitle, type Typed } from './SignInParts'

const look = { input: 'h-9 rounded-md px-3 text-sm md:text-sm', button: 'h-9 rounded-md' }

const identifier = (text: string) => shortName(text).replaceAll('-', '_')

/** The statement so far. Muted parts are still to be filled in. */
function statement({ step, organization, providers, opening }: SignInFlow, typed: Typed) {
  const keyword = (text: string) => <span className="font-medium text-primary">{text}</span>
  const blank = (text: string) => <span className="text-muted-foreground/70">{text}</span>
  const where = organization ?? typed.organization
  const lines: ReactNode[] = [
    <span key="host" className="text-muted-foreground">
      -- {window.location.host}
    </span>,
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
        {keyword('  AS')}{' '}
        {typed.email ? (
          <span className="text-emerald-700 dark:text-emerald-400">
            &apos;{typed.email.replaceAll("'", "''")}&apos;
          </span>
        ) : (
          blank("'you'")
        )}
      </>,
      <>
        {keyword('  WITH')} {typed.hasPassword ? 'password' : blank('password')};
      </>,
    )
  return lines
}

/**
 * Developer infrastructure: split like Supabase’s and Neon’s pages, but the other
 * half is a query that writes itself while you sign in.
 */
export function DeveloperSignIn(props: SignInProps) {
  const brand = useBrand()
  const flow = useSignIn(props)
  const [typed, setTyped] = useState<Typed>({})
  const lines = statement(flow, typed)
  return (
    <main className="grid min-h-full bg-background lg:grid-cols-[minmax(26rem,2fr)_3fr]">
      <div className="flex flex-col px-6 py-6 sm:px-10">
        <div className="flex items-center justify-between gap-4">
          <brand.LogoLockup size={22} className="text-foreground" />
          <ThemeSelector />
        </div>
        <div className="m-auto w-full max-w-sm py-12">
          <h1 className="font-heading text-2xl font-semibold tracking-tight">
            {signInTitle(flow)}
          </h1>
          <SignInSteps flow={flow} look={look} onType={setTyped} />
        </div>
      </div>
      <div
        aria-hidden="true"
        className="hidden min-w-0 flex-col border-l bg-sidebar font-mono text-[0.9375rem] lg:flex"
      >
        <div className="flex h-10 shrink-0 items-center border-b text-xs">
          <span className="flex h-full items-center gap-2 border-r border-b-2 border-b-primary bg-background px-4">
            <Icon name="file-01" size={13} className="text-muted-foreground" /> sign-in.sql
          </span>
        </div>
        <ol className="my-auto leading-9">
          {lines.map((line, i) => (
            <li key={i} className={cn('flex gap-6 pr-8', i === lines.length - 1 && 'bg-primary/5')}>
              <span className="w-14 shrink-0 text-right text-xs leading-9 text-muted-foreground/60 select-none">
                {i + 1}
              </span>
              <span className="min-w-0 truncate whitespace-pre">
                {line}
                {i === lines.length - 1 && (
                  <span className="ml-1 inline-block h-4 w-0.5 translate-y-0.5 bg-primary motion-safe:animate-pulse" />
                )}
              </span>
            </li>
          ))}
        </ol>
        <div className="flex h-9 shrink-0 items-center gap-2 border-t px-4 font-sans text-xs text-muted-foreground">
          <span
            className={cn(
              'size-1.5 rounded-full',
              flow.opening ? 'bg-amber-500' : 'bg-muted-foreground/50',
            )}
          />
          {flow.opening ? 'Waiting for ' + flow.opening : 'Not signed in'}
        </div>
      </div>
    </main>
  )
}
