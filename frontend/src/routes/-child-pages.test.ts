import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import type { AnyRoute } from '@tanstack/react-router'
import { describe, expect, it } from 'vitest'
import { getRouter } from '#/router'

const routesDir = dirname(fileURLToPath(import.meta.url))

const childrenOf = (route: AnyRoute) => Object.values<AnyRoute>(route.children ?? {})

function parentRoutes(route: AnyRoute): AnyRoute[] {
  const children = childrenOf(route)
  return children.length === 0 ? [] : [route, ...children.flatMap(parentRoutes)]
}

/** The file of a route: "/orgs/$org_slug" is orgs.$org_slug.tsx. */
function routeFile(route: AnyRoute) {
  return route.isRoot ? '__root.tsx' : `${route.id.slice(1).replaceAll('/', '.')}.tsx`
}

describe('routes with child pages', () => {
  // Checks only that the file has an outlet, not when it is shown.
  it('have an outlet, without which the address of a child shows its parent', () => {
    const files = parentRoutes(getRouter().routeTree).map(routeFile)
    expect(files).toContain('orgs.$org_slug.policies.tsx')

    const withoutOutlet = files.filter(
      (file) => !readFileSync(join(routesDir, file), 'utf-8').includes('<Outlet'),
    )
    expect(withoutOutlet).toEqual([])
  })
})
