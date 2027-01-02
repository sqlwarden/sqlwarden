import { useEffect, useId, useState, type ReactNode } from 'react'
import { Button } from '#/components/ui/button'
import { Input } from '#/components/ui/input'
import { PasswordInput } from '#/components/ui/password-input'
import { cn } from '#/lib/utils'
import { findOrganization, type SignInFlow } from './signInFlow'

export type Look = { input: string; button: string }
/** What a design may show of what is typed. A password is only ever a yes or no. */
export type Typed = { email?: string; hasPassword?: boolean; organization?: string }
type FormProps = { look: Look; onType?: (typed: Typed) => void }

/** Whoever shows what was typed must forget it once the fields are gone. */
function useForget(onType?: (typed: Typed) => void) {
  useEffect(() => () => onType?.({}), [onType])
}

export function signInTitle({ step, organization }: SignInFlow) {
  if (step === 'opening') return 'Opening ' + organization + '’s sign-in'
  if (step === 'find') return 'Which organization?'
  if (step === 'trouble') return 'Trouble signing in?'
  return organization ? 'Sign in to ' + organization : 'Sign in'
}

function intro({ step, organization }: SignInFlow) {
  if (step === 'opening') return 'Finish signing in there. You’ll come back here afterwards.'
  if (step === 'find') return 'Its short name is at the end of the sign-in link you were given.'
  if (step === 'trouble')
    return (
      'Ask an owner of ' +
      organization +
      ' for help. If you’re an owner, you can sign in with your password.'
    )
  return null
}

export function Field({
  label,
  error,
  children,
}: {
  label: string
  error?: string
  children: (props: {
    id: string
    'aria-invalid': true | undefined
    'aria-describedby': string
  }) => ReactNode
}) {
  const id = useId()
  return (
    <div className="grid gap-1.5">
      <label htmlFor={id} className="font-medium">
        {label}
      </label>
      {children({
        id,
        'aria-invalid': error ? true : undefined,
        'aria-describedby': id + 'error',
      })}
      <p id={id + 'error'} role="alert" className="text-xs text-destructive empty:hidden">
        {error}
      </p>
    </div>
  )
}

export function Form({
  look,
  submit,
  onSubmit,
  children,
}: {
  look: Look
  submit: string
  onSubmit: () => void
  children: ReactNode
}) {
  return (
    <form
      noValidate
      className="grid gap-4 text-sm"
      onSubmit={(e) => {
        e.preventDefault()
        onSubmit()
      }}
    >
      {children}
      <Button type="submit" className={cn('mt-1 w-full text-sm', look.button)}>
        {submit}
      </Button>
    </form>
  )
}

function PasswordForm({ look, onType }: FormProps) {
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [tried, setTried] = useState(false)
  useForget(onType)
  return (
    <Form
      look={look}
      submit="Sign in"
      onSubmit={() => {
        setTried(true)
        if (email.trim() && password) window.location.hash = 'home'
      }}
    >
      <Field label="Email" error={tried && !email.trim() ? 'Enter your email address.' : undefined}>
        {(field) => (
          <Input
            {...field}
            autoFocus
            type="email"
            autoComplete="email"
            className={look.input}
            value={email}
            onChange={(e) => {
              setEmail(e.target.value)
              onType?.({ email: e.target.value, hasPassword: password !== '' })
            }}
          />
        )}
      </Field>
      <Field label="Password" error={tried && !password ? 'Enter your password.' : undefined}>
        {(field) => (
          <PasswordInput
            {...field}
            autoComplete="current-password"
            className={look.input}
            value={password}
            onChange={(e) => {
              setPassword(e.target.value)
              onType?.({ email, hasPassword: e.target.value !== '' })
            }}
          />
        )}
      </Field>
    </Form>
  )
}

function FindForm({ flow, look, onType }: FormProps & { flow: SignInFlow }) {
  const [text, setText] = useState('')
  const [error, setError] = useState('')
  useForget(onType)
  return (
    <Form
      look={look}
      submit="Continue"
      onSubmit={() => {
        const found = findOrganization(text)
        if (found) flow.enter(found.name)
        else
          setError(
            text.trim()
              ? 'No organization has that name. Check your invitation or ask whoever invited you.'
              : 'Enter the organization’s short name.',
          )
      }}
    >
      <Field label="Short name" error={error}>
        {(field) => (
          <Input
            {...field}
            autoFocus
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            placeholder="acharya-cloud"
            className={look.input}
            value={text}
            onChange={(e) => {
              setText(e.target.value)
              setError('')
              onType?.({ organization: e.target.value })
            }}
          />
        )}
      </Field>
    </Form>
  )
}

export function TextLink({ onClick, children }: { onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="rounded-sm text-left underline underline-offset-4 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
    >
      {children}
    </button>
  )
}

/** Everything under the title. The designs differ in what surrounds it. */
export function SignInSteps({ flow, look, onType }: FormProps & { flow: SignInFlow }) {
  const { step, organization, providers, leave, back } = flow
  const text = intro(flow)
  return (
    <>
      {text && (
        <p
          role={step === 'opening' ? 'status' : undefined}
          className="mt-2 text-sm text-muted-foreground"
        >
          {text}
        </p>
      )}
      <div className="mt-7">
        {step === 'providers' && (
          <div className="grid gap-2.5">
            {providers.map((name) => (
              <Button
                key={name}
                variant={providers.length === 1 ? 'default' : 'outline'}
                className={cn('w-full text-sm', look.button)}
                onClick={() => flow.open(name)}
              >
                Continue with {name}
              </Button>
            ))}
          </div>
        )}
        {(step === 'password' || step === 'trouble') && (
          <PasswordForm key={step + organization} look={look} onType={onType} />
        )}
        {step === 'find' && <FindForm flow={flow} look={look} onType={onType} />}
        {step === 'opening' && (
          <Button
            variant="outline"
            className={cn('w-full text-sm', look.button)}
            onClick={flow.cancel}
          >
            Cancel
          </Button>
        )}
      </div>
      <div className="mt-6 grid justify-items-start gap-2.5 text-[0.8125rem] text-muted-foreground">
        {step === 'opening' && (
          <a href="#home" className="underline underline-offset-4">
            Preview only: finish signing in
          </a>
        )}
        {step === 'providers' &&
          (flow.passwordAllowed ? (
            <TextLink onClick={() => flow.show('password')}>Use a password instead</TextLink>
          ) : (
            <TextLink onClick={() => flow.show('trouble')}>Trouble signing in?</TextLink>
          ))}
        {step === 'password' && !organization && (
          <TextLink onClick={() => flow.show('find')}>Use single sign-on</TextLink>
        )}
        {back && step !== 'opening' && <TextLink onClick={back}>Back</TextLink>}
        {!back && leave && step !== 'opening' && (
          <TextLink onClick={leave}>Not {organization}?</TextLink>
        )}
      </div>
    </>
  )
}
