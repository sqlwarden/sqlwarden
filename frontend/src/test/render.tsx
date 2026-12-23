import type { ReactElement, ReactNode } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider, createMemoryHistory } from '@tanstack/react-router'
import {
  render,
  renderHook,
  waitFor,
  type RenderHookOptions,
  type RenderOptions,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect } from 'vitest'
import { getRouter } from '#/router'

/** Upper bound for importing a route's code; kept below the test timeout for a clearer error. */
const ROUTE_LOAD_TIMEOUT_MS = 20_000

export function createTestQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
        gcTime: Infinity,
        staleTime: 0,
      },
      mutations: {
        retry: false,
      },
    },
  })
}

function providerWrapper(queryClient: QueryClient) {
  return function TestProviders({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  }
}

export function renderWithProviders(
  ui: ReactElement,
  options: RenderOptions & { queryClient?: QueryClient } = {},
) {
  const { queryClient = createTestQueryClient(), ...renderOptions } = options
  return {
    queryClient,
    user: userEvent.setup(),
    ...render(ui, { wrapper: providerWrapper(queryClient), ...renderOptions }),
  }
}

export function renderHookWithProviders<Result, Props>(
  hook: (initialProps: Props) => Result,
  options: RenderHookOptions<Props> & { queryClient?: QueryClient } = {},
) {
  const { queryClient = createTestQueryClient(), ...renderOptions } = options
  return {
    queryClient,
    ...renderHook(hook, { wrapper: providerWrapper(queryClient), ...renderOptions }),
  }
}

/**
 * Renders the app at `initialEntry` and waits until the router has loaded and
 * committed the first page, after any redirects. The first visit to a route
 * imports its code, which can take seconds on a busy machine, so callers only
 * wait for the page's own data.
 */
export async function renderRoute(initialEntry: string) {
  const queryClient = createTestQueryClient()
  const history = createMemoryHistory({ initialEntries: [initialEntry] })
  const router = getRouter({ history })

  const view = render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  await waitFor(
    () => {
      expect(router.state.status).toBe('idle')
      expect(router.state.resolvedLocation?.href).toBe(router.state.location.href)
    },
    { timeout: ROUTE_LOAD_TIMEOUT_MS },
  )

  return { history, queryClient, router, user: userEvent.setup(), ...view }
}
