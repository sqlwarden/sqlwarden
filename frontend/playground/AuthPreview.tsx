import { useState } from 'react'
import { AmbientBackground } from '#/components/auth/AmbientBackground'
import { LoginForm } from '#/components/auth/LoginForm'
import { LoginSurface } from '#/components/auth/LoginSurface'
import { Button } from '#/components/ui/button'
import { Input } from '#/components/ui/input'
import { PasswordInput } from '#/components/ui/password-input'

export function AuthPreview({ signup }: { signup: boolean }) {
  const [organization, setOrganization] = useState(false)
  const [email, setEmail] = useState('maya@example.org')
  const [password, setPassword] = useState('demo-only')
  const [confirm, setConfirm] = useState('demo-only')
  const [name, setName] = useState('Maya Chen')
  const [error, setError] = useState('')
  const [company, setCompany] = useState('Acme Labs')
  const [slug, setSlug] = useState('acme-labs')
  const title = !signup
    ? 'Sign in'
    : organization
      ? 'Create your organization'
      : 'Create your instance administrator account'
  return (
    <main className="isolate relative overflow-hidden [&>div.relative]:min-h-[calc(100svh-3rem)]">
      <AmbientBackground />
      <LoginSurface
        title={title}
        description={
          !signup
            ? 'Enter your credentials to access your organizations.'
            : organization
              ? 'You will be this organization’s first owner.'
              : undefined
        }
        footer={
          <div className="space-y-2 text-center text-xs text-muted-foreground">
            <p>Preview only. Use sample credentials.</p>
            <a
              className="font-medium text-foreground underline-offset-4 hover:underline"
              href={signup ? '#login' : '#signup'}
            >
              {signup ? 'Back to sign in' : 'Sign up'}
            </a>
          </div>
        }
      >
        {!signup ? (
          <LoginForm
            email={email}
            password={password}
            isPending={false}
            onEmailChange={setEmail}
            onPasswordChange={setPassword}
            emailError={error}
            onSubmit={(e) => {
              e.preventDefault()
              if (!email.trim() || !password) setError('Enter an email address and password.')
              else window.location.hash = 'home'
            }}
          />
        ) : (
          <form
            autoComplete="off"
            className="grid gap-4 text-sm [&_input]:h-10 [&_label]:grid [&_label]:gap-1.5"
            onSubmit={(e) => {
              e.preventDefault()
              if (organization) {
                window.location.hash = 'login'
                return
              }
              if (password !== confirm) {
                setError('Passwords must match.')
                return
              }
              setError('')
              setOrganization(true)
            }}
          >
            {organization ? (
              <div key="organization" className="grid gap-4">
                <label>
                  Organization name
                  <Input required value={company} onChange={(e) => setCompany(e.target.value)} />
                </label>
                <label>
                  Organization slug
                  <Input
                    required
                    pattern="[a-z0-9]+(-[a-z0-9]+)*"
                    value={slug}
                    onChange={(e) => setSlug(e.target.value)}
                  />
                </label>
              </div>
            ) : (
              <>
                <label>
                  Full name
                  <Input required value={name} onChange={(e) => setName(e.target.value)} />
                </label>
                <label>
                  Email address
                  <Input
                    type="email"
                    required
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                  />
                </label>
                <label htmlFor="preview-password">Password</label>
                <PasswordInput
                  id="preview-password"
                  autoComplete="new-password"
                  required
                  minLength={8}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                />
                <label htmlFor="preview-repeat">Confirm password</label>
                <PasswordInput
                  id="preview-repeat"
                  autoComplete="new-password"
                  required
                  value={confirm}
                  onChange={(e) => setConfirm(e.target.value)}
                />
              </>
            )}
            {error && (
              <p role="alert" className="text-destructive">
                {error}
              </p>
            )}
            <Button type="submit" className="h-10 text-sm">
              Continue
            </Button>
            {organization && (
              <Button type="button" variant="ghost" onClick={() => setOrganization(false)}>
                Back
              </Button>
            )}
          </form>
        )}
      </LoginSurface>
    </main>
  )
}
