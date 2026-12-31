import { useId, useState, type ReactNode } from 'react'
import { AmbientBackground } from '#/components/auth/AmbientBackground'
import { LoginSurface } from '#/components/auth/LoginSurface'
import { Button } from '#/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '#/components/ui/select'
import { Icon } from '#/lib/icons'
import { plural } from './accessData'
import {
  agentConnections,
  lifetimes,
  rank,
  untilDate,
  type AgentPolicy,
  type Amount,
  type Choices,
} from './agentData'
import { ConnectionPicker } from './ConnectionPicker'
import { organizations } from './sampleData'

export const requests = [
  'First time',
  'Approving again',
  'From a website',
  'Expired',
  'Not valid',
] as const
export type AgentRequest = (typeof requests)[number]

const app = 'Claude'
const earlier: Choices = { 'Commerce/1': 'read', 'Commerce/2': 'change' }

function Screen({
  title,
  description,
  children,
}: {
  title: string
  description?: string
  children: ReactNode
}) {
  return (
    <main className="relative isolate overflow-hidden [&>div.relative]:min-h-[calc(100svh-3rem)]">
      <AmbientBackground />
      <LoginSurface title={title} description={description} className="max-w-[560px] p-5 sm:p-8">
        {children}
      </LoginSurface>
    </main>
  )
}

function Message({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Screen title={title}>
      <div className="grid gap-4 text-center text-sm text-muted-foreground">{children}</div>
    </Screen>
  )
}

/** What someone sees in the browser after an app asks to use SQLWarden for them. */
export function ApproveAccessPage({
  request,
  policy,
  amount,
}: {
  request: AgentRequest
  /** The setting of the first organization. The other one always allows agents. */
  policy: AgentPolicy
  amount: Amount
}) {
  const again = request === 'Approving again'
  const [organization, setOrganization] = useState(organizations[0].name)
  const [answer, setAnswer] = useState<'allowed' | 'denied' | null>(null)
  const [days, setDays] = useState(30)
  const [error, setError] = useState('')
  const id = useId()
  const setting = organization === organizations[0].name ? policy : 'On'
  const readOnly = setting === 'Read-only'
  const connections = agentConnections(organization, amount)
  const [choices, setChoices] = useState<Choices>(() =>
    Object.fromEntries(
      connections
        .filter((c) => again && earlier[c.key])
        .map((c) => [c.key, readOnly ? 'read' : earlier[c.key]]),
    ),
  )
  const chosen = connections.flatMap((c) => choices[c.key] ?? [])
  const changing = chosen.filter((level) => rank(level) >= rank('change')).length

  if (request === 'Not valid')
    return (
      <Message title="This request isn’t valid">
        <p>The app sent something SQLWarden can’t accept, so nothing was shared.</p>
        <p>Go back to the app and connect again. If it keeps happening, tell whoever makes it.</p>
      </Message>
    )
  if (request === 'Expired')
    return (
      <Message title="This request has expired">
        <p>Nothing was shared. Go back to the app and connect again.</p>
      </Message>
    )
  if (answer)
    return (
      <Message title={'Returning to ' + app}>
        <p>
          {answer === 'allowed'
            ? app + ' is connected. You can change or end this in Agent access.'
            : 'You didn’t give it access.'}
        </p>
        <p>If nothing happens, you can close this tab.</p>
        <Button type="button" variant="ghost" onClick={() => setAnswer(null)}>
          Preview only: back to the request
        </Button>
      </Message>
    )

  return (
    <Screen
      title={app + ' wants to use your databases'}
      description="Choose what it can reach. It works as you, and never sees saved passwords."
    >
      <form
        className="grid gap-6 text-sm"
        onSubmit={(e) => {
          e.preventDefault()
          if (chosen.length === 0) setError('Choose at least one connection.')
          else setAnswer('allowed')
        }}
      >
        <div className="rounded-xl border p-4">
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5">
            <dt className="text-muted-foreground">Signed in as</dt>
            <dd className="flex flex-wrap gap-x-2">
              <span className="break-all">maya@acharya.cloud</span>
              <a
                href="#login"
                className="text-muted-foreground underline underline-offset-4 hover:text-foreground"
              >
                Not you?
              </a>
            </dd>
            <dt className="text-muted-foreground">Returns to</dt>
            <dd>
              {request === 'From a website' ? (
                <span className="font-mono text-xs break-all">https://claude.ai</span>
              ) : (
                'An app on this computer'
              )}
            </dd>
          </dl>
          <p className="mt-3 flex gap-2 border-t pt-3 text-xs text-muted-foreground">
            <Icon name="alert-triangle" size={14} className="mt-0.5 shrink-0" />
            SQLWarden can’t check that this is really {app}. Continue only if you just started
            connecting it.
          </p>
        </div>
        {again && (
          <p className="-mb-2 text-muted-foreground">
            You approved {app} before. Your earlier choices are filled in.
          </p>
        )}
        <div className="grid gap-2">
          <label htmlFor={id + 'org'} className="font-medium">
            Organization
          </label>
          <Select
            items={organizations.map((o) => ({ value: o.name, label: o.name }))}
            value={organization}
            onValueChange={(next) => {
              if (!next || next === organization) return
              setOrganization(next)
              setChoices({})
              setError('')
            }}
          >
            <SelectTrigger id={id + 'org'} className="w-full data-[size=default]:h-9 text-sm">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {organizations.map((o) => (
                <SelectItem key={o.name} value={o.name}>
                  {o.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        {setting === 'Off' ? (
          <Notice title={'Agents are turned off in ' + organization}>
            An Owner or Administrator can turn them on in the organization’s settings.
          </Notice>
        ) : connections.length === 0 ? (
          <Notice title="You have no connections to share here">
            Ask for a role on a connection first, or choose another organization.
          </Notice>
        ) : (
          <>
            <fieldset aria-describedby={id + 'error'}>
              <legend className="font-medium">Connections</legend>
              <p className="mt-0.5 mb-2 text-xs text-muted-foreground">
                {readOnly
                  ? organization + ' only lets agents read.'
                  : 'Each one starts with reading data. You can’t give more than you have yourself.'}
              </p>
              <ConnectionPicker
                key={organization}
                connections={connections}
                value={choices}
                readOnly={readOnly}
                onChange={(next) => {
                  setChoices(next)
                  setError('')
                }}
              />
              <p
                id={id + 'error'}
                role="alert"
                className="mt-2 text-xs text-destructive empty:hidden"
              >
                {error}
              </p>
            </fieldset>
            <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
              <div>
                <label htmlFor={id + 'days'} className="font-medium">
                  Ends after
                </label>
                <p className="text-xs text-muted-foreground">On {untilDate(days)}</p>
              </div>
              <Select
                items={lifetimes.map((n) => ({ value: n, label: plural(n, 'day') }))}
                value={days}
                onValueChange={(next) => {
                  if (next) setDays(next)
                }}
              >
                <SelectTrigger id={id + 'days'} className="w-32 data-[size=default]:h-9 text-sm">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {lifetimes.map((n) => (
                    <SelectItem key={n} value={n}>
                      {plural(n, 'day')}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </>
        )}
        <div className="grid gap-3 border-t pt-5">
          {chosen.length > 0 && (
            <p aria-live="polite">
              <span className="font-medium">{plural(chosen.length, 'connection')}</span>
              {changing > 0
                ? ', ' +
                  changing +
                  ' with changes allowed. SQLWarden won’t ask you before each change.'
                : ', no changes allowed.'}
            </p>
          )}
          <div className="grid grid-cols-2 gap-3">
            <Button
              type="button"
              variant="outline"
              className="h-10 text-sm"
              onClick={() => setAnswer('denied')}
            >
              Deny
            </Button>
            <Button
              type="submit"
              className="h-10 text-sm"
              disabled={setting === 'Off' || connections.length === 0}
            >
              Allow
            </Button>
          </div>
        </div>
      </form>
    </Screen>
  )
}

function Notice({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div role="status" className="rounded-xl border bg-muted/40 px-4 py-6 text-center">
      <p className="font-medium">{title}</p>
      <p className="mt-1 text-muted-foreground">{children}</p>
    </div>
  )
}
