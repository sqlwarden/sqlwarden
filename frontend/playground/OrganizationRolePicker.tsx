import { useId } from 'react'
import { organizationRoles, type AccessState, type OrganizationRole } from './accessData'

const help: Record<OrganizationRole, string> = {
  Owner: 'Full access to everything, including deleting the organization.',
  Administrator: 'Full access to every workspace, people, and settings.',
  'Access Manager': 'Decides who gets access, without reaching data.',
  Member: 'Only sees what they’re given access to.',
}

export function OrganizationRolePicker({
  legend,
  value,
  minimum = 'Member',
  locked = false,
  note,
  onChange,
}: {
  legend: string
  value: OrganizationRole
  /** The role a team already gives. Lower ones can’t be chosen. */
  minimum?: OrganizationRole
  locked?: boolean
  note?: string
  onChange: (role: OrganizationRole) => void
}) {
  const id = useId()
  const lowest = organizationRoles.indexOf(minimum)
  return (
    <fieldset disabled={locked}>
      <legend className="mb-1.5 text-sm font-medium">{legend}</legend>
      <div className="divide-y rounded-xl border">
        {organizationRoles.map((option, i) => (
          <label
            key={option}
            className="flex cursor-pointer gap-3 p-3 first:rounded-t-xl last:rounded-b-xl hover:bg-muted/40 has-disabled:cursor-default has-disabled:text-muted-foreground has-disabled:hover:bg-transparent has-focus-visible:outline-2 has-focus-visible:outline-ring"
          >
            <input
              type="radio"
              name={id}
              className="mt-0.5 size-4 accent-primary"
              checked={value === option}
              disabled={i > lowest}
              onChange={() => onChange(option)}
            />
            <span className="text-sm">
              {option}
              <span className="block text-xs text-muted-foreground">{help[option]}</span>
            </span>
          </label>
        ))}
      </div>
      {note && <p className="mt-2 text-xs text-muted-foreground">{note}</p>}
    </fieldset>
  )
}

/** Why the last owner who doesn’t depend on a directory can’t be changed. */
export function fallbackNote(state: AccessState, who: string) {
  return state.directory
    ? who +
        ' is the only owner who can sign in without your directory. Make another person added here an owner first, so an outage can’t lock everyone out.'
    : who + ' is the only owner. Make someone else an owner first.'
}
