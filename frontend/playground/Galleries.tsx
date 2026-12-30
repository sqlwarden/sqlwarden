import { useId, useState, type ReactNode } from 'react'
import { Alert, AlertTitle, AlertDescription } from '#/components/ui/alert'
import { Badge } from '#/components/ui/badge'
import { Button } from '#/components/ui/button'
import { Checkbox } from '#/components/ui/checkbox'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '#/components/ui/dialog'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '#/components/ui/dropdown-menu'
import { Input } from '#/components/ui/input'
import { Label } from '#/components/ui/label'
import {
  SidebarHeader,
  SidebarGroup,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuItem,
  SidebarSeparator,
} from '#/components/ui/sidebar'
import { Skeleton } from '#/components/ui/skeleton'
import { Switch } from '#/components/ui/switch'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '#/components/ui/table'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '#/components/ui/tabs'
import { Icon } from '#/lib/icons'

function Exhibit({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="min-w-0 space-y-3 rounded-lg border bg-card p-4 text-xs text-card-foreground">
      <h3 className="text-sm font-medium">{title}</h3>
      {children}
    </section>
  )
}

const connections = [
  {
    name: 'orders-primary',
    environment: 'Production',
    engine: 'PostgreSQL',
    database: 'orders',
    host: 'orders.internal',
  },
  {
    name: 'warehouse',
    environment: 'Production',
    engine: 'PostgreSQL',
    database: 'analytics',
    host: 'warehouse.internal',
  },
  {
    name: 'orders-sandbox',
    environment: 'Staging',
    engine: 'PostgreSQL',
    database: 'orders_test',
    host: 'sandbox.internal',
  },
]

export function NavigationGallery() {
  const [selected, select] = useState(connections[0])
  return (
    <Exhibit title="Sidebar & tabs">
      <div className="grid overflow-hidden rounded-md border sm:grid-cols-[12rem_1fr]">
        {/* SidebarProvider registers a window shortcut that persists its state in a cookie. */}
        <aside className="bg-sidebar text-sidebar-foreground sm:border-r">
          <SidebarHeader className="flex-row items-center px-3 py-3 font-medium">
            <Icon name="folder" size={16} />
            Commerce
          </SidebarHeader>
          <SidebarSeparator className="mx-0" />
          {['Production', 'Staging'].map((env) => (
            <SidebarGroup key={env}>
              <SidebarGroupLabel>{env}</SidebarGroupLabel>
              <SidebarMenu>
                {connections
                  .filter((c) => c.environment === env)
                  .map((c) => (
                    <SidebarMenuItem key={c.name}>
                      <Button
                        variant="ghost"
                        aria-pressed={selected === c}
                        className="w-full justify-start text-xs hover:bg-sidebar-accent aria-pressed:bg-sidebar-accent aria-pressed:text-sidebar-accent-foreground"
                        onClick={() => select(c)}
                      >
                        <Icon name="database" size={14} />
                        {c.name}
                      </Button>
                    </SidebarMenuItem>
                  ))}
              </SidebarMenu>
            </SidebarGroup>
          ))}
        </aside>
        <div className="min-w-0 space-y-3 bg-background p-4">
          <div className="flex flex-wrap items-center gap-2 font-medium">
            {selected.name}
            <Badge variant="outline">{selected.environment}</Badge>
          </div>
          <Tabs defaultValue="details">
            <TabsList variant="line">
              <TabsTrigger value="details">Details</TabsTrigger>
              <TabsTrigger value="sessions">Database sessions</TabsTrigger>
            </TabsList>
            <TabsContent value="details">
              <dl className="grid grid-cols-[auto_1fr] gap-x-5 gap-y-3 py-3">
                {Object.entries({
                  Engine: selected.engine,
                  Host: selected.host,
                  Database: selected.database,
                }).map(([key, value]) => (
                  <div className="contents" key={key}>
                    <dt className="text-muted-foreground">{key}</dt>
                    <dd className="break-all font-mono">{value}</dd>
                  </div>
                ))}
              </dl>
            </TabsContent>
            <TabsContent value="sessions" className="py-5 text-muted-foreground">
              No open database sessions for {selected.name}.
            </TabsContent>
          </Tabs>
        </div>
      </div>
    </Exhibit>
  )
}

export function ControlsGallery() {
  const id = useId()
  const [name, setName] = useState('Weekly orders')
  const [saved, setSaved] = useState(false)
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <Exhibit title="Text fields & actions">
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault()
            setSaved(true)
          }}
        >
          <Label htmlFor={id}>Query name</Label>
          <Input
            id={id}
            value={name}
            onChange={(e) => {
              setName(e.target.value)
              setSaved(false)
            }}
          />
          <div className="flex flex-wrap items-center gap-2">
            <Button type="submit" disabled={!name.trim() || saved}>
              {saved ? 'Saved' : 'Save favorite'}
            </Button>
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setName('Weekly orders')
                setSaved(false)
              }}
            >
              Reset
            </Button>
            <Button type="button" variant="ghost" disabled>
              Share
            </Button>
          </div>
        </form>
      </Exhibit>
      <Exhibit title="Editor preferences">
        <Label className="flex items-center justify-between">
          Show line numbers
          <Switch defaultChecked />
        </Label>
        <Label className="flex items-center justify-between">
          Wrap long lines
          <Switch />
        </Label>
        <Label className="flex items-center gap-2 border-t pt-3">
          <Checkbox defaultChecked />
          Confirm before closing unsaved tabs
        </Label>
      </Exhibit>
    </div>
  )
}

export function FeedbackGallery() {
  const [connected, setConnected] = useState(true)
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <Exhibit title="Alerts & loading">
        <Alert>
          <AlertTitle>Export ready</AlertTitle>
          <AlertDescription>orders.csv · 1,248 rows</AlertDescription>
        </Alert>
        <Alert variant="destructive">
          <AlertTitle>Connection failed</AlertTitle>
          <AlertDescription>Check the host and port, then try again.</AlertDescription>
        </Alert>
        <div className="space-y-2" aria-label="Loading results" role="status">
          <Skeleton className="h-3 w-2/3" />
          <Skeleton className="h-3 w-1/2" />
        </div>
      </Exhibit>
      <Exhibit title="Confirmation dialog">
        <div className="flex flex-wrap items-center gap-2">
          <Icon name="database" size={16} />
          orders-sandbox
          <Badge variant="secondary">{connected ? 'Connected' : 'Disconnected'}</Badge>
        </div>
        {connected ? (
          <Dialog>
            <DialogTrigger render={<Button variant="outline" />}>Disconnect</DialogTrigger>
            <DialogContent>
              <DialogHeader>
                <DialogTitle>Disconnect from orders-sandbox?</DialogTitle>
                <DialogDescription>
                  This closes your database session. Uncommitted changes will be rolled back.
                </DialogDescription>
              </DialogHeader>
              <DialogFooter>
                <DialogClose render={<Button variant="outline" />}>Cancel</DialogClose>
                <DialogClose
                  render={<Button variant="destructive" />}
                  onClick={() => setConnected(false)}
                >
                  Disconnect
                </DialogClose>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        ) : (
          <Button onClick={() => setConnected(true)}>Reconnect</Button>
        )}
      </Exhibit>
    </div>
  )
}

const queries = [
  { file: 'weekly_orders.sql', connection: 'warehouse', status: 'Completed', duration: '184 ms' },
  { file: 'inventory.sql', connection: 'orders-primary', status: 'Completed', duration: '42 ms' },
  { file: 'backfill.sql', connection: 'orders-sandbox', status: 'Failed', duration: '12 ms' },
  { file: 'cohorts.sql', connection: 'warehouse', status: 'Canceled', duration: '1.8 s' },
]
export function DataGallery() {
  const [search, setSearch] = useState('')
  const [status, setStatus] = useState('All statuses')
  const rows = queries.filter(
    (q) =>
      (status === 'All statuses' || q.status === status) &&
      `${q.file} ${q.connection}`.toLowerCase().includes(search.trim().toLowerCase()),
  )
  return (
    <Exhibit title="Query history">
      <div className="flex flex-wrap items-center gap-2">
        <Input
          type="search"
          aria-label="Filter queries"
          placeholder="Filter by file or connection"
          className="max-w-xs"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
        <DropdownMenu>
          <DropdownMenuTrigger render={<Button variant="outline" />}>
            {status}
            <Icon name="chevron-down" size={14} />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start">
            {['All statuses', 'Completed', 'Failed', 'Canceled'].map((item) => (
              <DropdownMenuItem key={item} onClick={() => setStatus(item)}>
                {item}
              </DropdownMenuItem>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
      <div className="overflow-hidden rounded-md border">
        <Table>
          <TableHeader className="bg-muted">
            <TableRow>
              <TableHead>File</TableHead>
              <TableHead>Connection</TableHead>
              <TableHead>Status</TableHead>
              <TableHead className="text-right">Duration</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((q) => (
              <TableRow key={q.file}>
                <TableCell className="font-mono">{q.file}</TableCell>
                <TableCell>{q.connection}</TableCell>
                <TableCell>
                  <Badge
                    variant={
                      q.status === 'Failed'
                        ? 'destructive'
                        : q.status === 'Canceled'
                          ? 'outline'
                          : 'secondary'
                    }
                  >
                    {q.status}
                  </Badge>
                </TableCell>
                <TableCell className="text-right tabular-nums">{q.duration}</TableCell>
              </TableRow>
            ))}
            {!rows.length && (
              <TableRow>
                <TableCell colSpan={4} className="h-24 text-center text-muted-foreground">
                  No matching queries.{' '}
                  <Button
                    variant="link"
                    onClick={() => {
                      setSearch('')
                      setStatus('All statuses')
                    }}
                  >
                    Clear filters
                  </Button>
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </div>
    </Exhibit>
  )
}
