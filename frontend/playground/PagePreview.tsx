import { useState, useSyncExternalStore, type ReactNode } from 'react'
import { Button } from '#/components/ui/button'
import { Sheet, SheetContent, SheetTitle, SheetTrigger } from '#/components/ui/sheet'
import { Appearance } from './Appearance'
import { signInSetups, type SignInSetup } from './directoryData'
import { AuthPreview } from './AuthPreview'
import { pageStates, type PageState } from './ConnectionsPage'
import {
  home,
  styles,
  workspaceNavs,
  type Place,
  type SidebarStyle,
  type WorkspaceNav,
} from './navigation'
import { OrganizationPreview } from './OrganizationPreview'
import { PlanPage } from './PlanPage'

function subscribe(callback: () => void) {
  window.addEventListener('hashchange', callback)
  return () => window.removeEventListener('hashchange', callback)
}
const pages = [
  ['#map', 'Product map'],
  ['#home', 'Organization'],
  ['#connections', 'Connections'],
  ['#environments', 'Environments'],
  ['#sessions', 'Database sessions'],
  ['#members', 'Members'],
  ['#teams', 'Teams'],
  ['#access', 'Role assignments'],
  ['#roles', 'Roles'],
  ['#login', 'Login'],
  ['#signup', 'Sign up'],
]
const layouts = ['Regular', 'Inset', 'Island'] as const
const amounts = ['Small', 'Large'] as const
const sizes = ['Small', '40', '100'] as const
const modes = ['Expanded', 'Icons', 'Hidden'] as const
const withDirectory = ['#members', '#teams', '#access', '#roles']
const starts: Partial<Record<string, Place>> = {
  '#home': home,
  '#connections': { workspace: 'Analytics', page: 'Connections' },
  '#environments': { workspace: 'Analytics', page: 'Environments' },
  '#sessions': { workspace: 'Analytics', page: 'Database sessions' },
  '#members': { workspace: null, page: 'Members' },
  '#teams': { workspace: null, page: 'Teams' },
  '#access': { workspace: null, page: 'Role assignments' },
  '#roles': { workspace: null, page: 'Roles' },
}
export type Layout = (typeof layouts)[number]
export type SidebarMode = (typeof modes)[number]

function Choice<T extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string
  options: readonly T[]
  value: T
  onChange: (value: T) => void
}) {
  return (
    <label className="flex items-center gap-1.5 text-zinc-400">
      {label}
      <select
        className="h-7 rounded-md border border-white/15 bg-zinc-800 px-1.5 text-zinc-100"
        value={value}
        onChange={(e) => {
          const next = options.find((option) => option === e.target.value)
          if (next) onChange(next)
        }}
      >
        {options.map((option) => (
          <option key={option}>{option}</option>
        ))}
      </select>
    </label>
  )
}

export function PagePreview({ children }: { children: ReactNode }) {
  const hash = useSyncExternalStore(subscribe, () => window.location.hash)
  const [style, setStyle] = useState<SidebarStyle>('Quiet productivity')
  const [layout, setLayout] = useState<Layout>('Inset')
  const [mode, setMode] = useState<SidebarMode>('Expanded')
  const [data, setData] = useState<(typeof amounts)[number]>('Large')
  const [size, setSize] = useState<(typeof sizes)[number]>('40')
  const [nav, setNav] = useState<WorkspaceNav>('Switch')
  const [state, setState] = useState<PageState>('Ready')
  const [setup, setSetup] = useState<SignInSetup>('Directory sync')
  const [focus, setFocus] = useState(false)
  const start = starts[hash]
  // The large sample also needs the people from the directory.
  const large = start?.workspace && data === 'Large'
  const effectiveSetup = withDirectory.includes(hash)
    ? setup
    : large
      ? 'Directory sync'
      : 'Invites only'
  if (!pages.some(([url]) => hash === url)) return <>{children}</>
  return (
    <div className="flex h-dvh flex-col overflow-hidden">
      {hash === '#map' ? (
        <PlanPage />
      ) : start ? (
        <OrganizationPreview
          key={hash + effectiveSetup}
          setup={effectiveSetup}
          start={start}
          style={style}
          layout={layout}
          mode={mode}
          setMode={setMode}
          nav={nav}
          state={state}
          count={size === 'Small' ? 0 : Number(size)}
        />
      ) : (
        <div className="min-h-0 flex-1 overflow-auto">
          <AuthPreview key={hash} signup={hash === '#signup'} />
        </div>
      )}
      <footer
        className={
          focus
            ? 'absolute right-3 bottom-3 z-20'
            : 'flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 border-t border-black bg-zinc-950 px-3 py-2 text-xs text-zinc-100 [color-scheme:dark]'
        }
      >
        {!focus && (
          <>
            <a href="#components" className="font-semibold hover:underline">
              ← Storyboard
            </a>
            <nav aria-label="Page previews" className="flex gap-1">
              {pages.map(([url, name]) => (
                <a
                  key={url}
                  href={url}
                  aria-current={hash === url ? 'page' : undefined}
                  className="rounded-md px-2 py-1.5 text-zinc-400 hover:text-white aria-[current]:bg-white/15 aria-[current]:text-white"
                >
                  {name}
                </a>
              ))}
            </nav>
            {start && (
              <div className="flex flex-wrap items-center gap-2.5">
                <Choice label="Sidebar" options={styles} value={style} onChange={setStyle} />
                <Choice label="Layout" options={layouts} value={layout} onChange={setLayout} />
                <Choice
                  label="In a workspace"
                  options={workspaceNavs}
                  value={nav}
                  onChange={setNav}
                />
                {start?.workspace && (
                  <Choice
                    label="Page state"
                    options={pageStates}
                    value={state}
                    onChange={setState}
                  />
                )}
                {start?.workspace && (
                  <Choice label="Data" options={amounts} value={data} onChange={setData} />
                )}
                {withDirectory.includes(hash) && (
                  <Choice
                    label="Sign-in"
                    options={signInSetups}
                    value={setup}
                    onChange={setSetup}
                  />
                )}
                <Choice label="Workspaces" options={sizes} value={size} onChange={setSize} />
                <div className="hidden md:block">
                  <Choice label="Mode" options={modes} value={mode} onChange={setMode} />
                </div>
              </div>
            )}
            <Sheet>
              <SheetTrigger
                render={
                  <Button
                    className="ml-auto border-white/20 bg-zinc-800 text-zinc-100 hover:bg-zinc-700"
                    variant="outline"
                  />
                }
              >
                Appearance
              </SheetTrigger>
              <SheetContent className="p-4 pt-12">
                <SheetTitle className="sr-only">Preview settings</SheetTitle>
                <Appearance />
              </SheetContent>
            </Sheet>
          </>
        )}
        <button
          className="shrink-0 whitespace-nowrap rounded-md bg-zinc-800 px-2 py-1.5 text-xs text-white shadow-sm hover:bg-zinc-700"
          onClick={() => setFocus(!focus)}
        >
          {focus ? 'Show storyboard' : 'Hide storyboard'}
        </button>
      </footer>
    </div>
  )
}
