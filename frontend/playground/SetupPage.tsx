import { useState } from 'react'
import { Input } from '#/components/ui/input'
import { PasswordInput } from '#/components/ui/password-input'
import type { AuthFrame, AuthFrameProps } from './authFrame'
import { blank, hostLine, identifier, keyword, quoted } from './queryParts'
import { shortName } from './signInFlow'
import { Field, Form, TextLink, type Look } from './SignInParts'

type Values = {
  name: string
  email: string
  password: string
  repeat: string
  organization: string
  /** Null until someone changes it, so it follows the organization's name. */
  slug: string | null
}
type Errors = Partial<Record<keyof Values, string>>

const sample: Values = {
  name: 'Maya Chen',
  email: 'maya@example.org',
  password: 'demo-only',
  repeat: 'demo-only',
  organization: 'Acme Labs',
  slug: null,
}

const slugOf = ({ organization, slug }: Values) =>
  slug ?? shortName(organization).replace(/^-|-$/g, '')

function accountErrors(values: Values): Errors {
  return {
    name: values.name.trim() ? undefined : 'Enter your name.',
    email: /^\S+@\S+$/.test(values.email.trim()) ? undefined : 'Enter a valid email address.',
    password: values.password.length >= 8 ? undefined : 'Use at least 8 characters.',
    repeat: values.repeat === values.password ? undefined : 'The passwords don’t match.',
  }
}

function organizationErrors(values: Values): Errors {
  return {
    organization: values.organization.trim() ? undefined : 'Enter a name.',
    slug: /^[a-z0-9]+(-[a-z0-9]+)*$/.test(slugOf(values))
      ? undefined
      : 'Use lowercase letters, numbers, and hyphens.',
  }
}

/** Creating the first account and organization of a new instance, in any of the designs. */
export function SetupPage({
  frame: Frame,
  side,
  backdrop,
}: Pick<AuthFrameProps, 'side' | 'backdrop'> & { frame: AuthFrame }) {
  const [values, setValues] = useState(sample)
  const [second, setSecond] = useState(false)
  const [tried, setTried] = useState(false)
  const errors = second ? organizationErrors(values) : accountErrors(values)
  const shown: Errors = tried ? errors : {}
  const set = (change: Partial<Values>) => setValues((now) => ({ ...now, ...change }))

  function submit() {
    if (Object.values(errors).some(Boolean)) return setTried(true)
    setTried(false)
    // Setup also signs the new account in.
    if (second) window.location.hash = 'home'
    else setSecond(true)
  }

  const text = (
    key: 'name' | 'email' | 'organization',
    label: string,
    look: Look,
    first = false,
  ) => (
    <Field label={label} error={shown[key]}>
      {(field) => (
        <Input
          {...field}
          autoFocus={first}
          type={key === 'email' ? 'email' : 'text'}
          autoComplete={key}
          className={look.input}
          value={values[key]}
          onChange={(e) => set({ [key]: e.target.value })}
        />
      )}
    </Field>
  )
  const secret = (key: 'password' | 'repeat', label: string, look: Look) => (
    <Field label={label} error={shown[key]}>
      {(field) => (
        <PasswordInput
          {...field}
          autoComplete="new-password"
          className={look.input}
          value={values[key]}
          onChange={(e) => set({ [key]: e.target.value })}
        />
      )}
    </Field>
  )

  return (
    <Frame
      side={side}
      backdrop={backdrop}
      title={second ? 'Create your organization' : 'Create your account'}
      form={(look) => (
        <>
          <p className="mt-2 mb-7 text-sm text-muted-foreground">
            Step {second ? 2 : 1} of 2.{' '}
            {second ? 'You’ll be its first owner.' : 'It will manage this SQLWarden instance.'}
          </p>
          <Form
            key={second ? 'organization' : 'account'}
            look={look}
            submit={second ? 'Finish setup' : 'Continue'}
            onSubmit={submit}
          >
            {second ? (
              <>
                {text('organization', 'Organization name', look, true)}
                <Field label="Short name" error={shown.slug}>
                  {(field) => (
                    <Input
                      {...field}
                      autoCapitalize="none"
                      autoCorrect="off"
                      spellCheck={false}
                      className={look.input}
                      value={slugOf(values)}
                      onChange={(e) => set({ slug: e.target.value })}
                    />
                  )}
                </Field>
              </>
            ) : (
              <>
                {text('name', 'Full name', look, true)}
                {text('email', 'Email', look)}
                {secret('password', 'Password', look)}
                {secret('repeat', 'Confirm password', look)}
              </>
            )}
          </Form>
          {second && (
            <div className="mt-6 text-[0.8125rem] text-muted-foreground">
              <TextLink
                onClick={() => {
                  setSecond(false)
                  setTried(false)
                }}
              >
                Back
              </TextLink>
            </div>
          )}
        </>
      )}
      query={{
        file: 'setup.sql',
        status: 'Step ' + (second ? 2 : 1) + ' of 2',
        lines: [
          hostLine(),
          <>
            {keyword('CREATE ACCOUNT')} {values.email ? quoted(values.email) : blank("'you'")}
          </>,
          <>
            {keyword('  WITH')} {values.password ? 'password' : blank('password')};
          </>,
          <>
            {keyword('CREATE ORGANIZATION')}{' '}
            {second && slugOf(values) ? identifier(slugOf(values)) : blank('your_organization')};
          </>,
        ],
      }}
    />
  )
}
