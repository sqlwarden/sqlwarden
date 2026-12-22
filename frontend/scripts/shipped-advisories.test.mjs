import { describe, expect, it } from 'vitest'
import { packageOf, splitAdvisories } from './shipped-advisories.mjs'

describe('packageOf', () => {
  it.each([
    ['/app/node_modules/yjs/dist/yjs.mjs', 'yjs', '/app/node_modules/yjs'],
    ['/app/node_modules/@a/b/index.js?v=1', '@a/b', '/app/node_modules/@a/b'],
    ['\0/app/node_modules/react/index.js?commonjs-module', 'react', '/app/node_modules/react'],
    ['/app/node_modules/a/node_modules/b/i.js', 'b', '/app/node_modules/a/node_modules/b'],
  ])('finds the package of %s', (file, name, dir) => {
    expect(packageOf(file)).toEqual({ name, dir })
  })

  it('ignores our own source', () => {
    expect(packageOf('/app/src/main.tsx')).toBeNull()
  })
})

describe('splitAdvisories', () => {
  const advisory = { severity: 'high', title: 't', url: 'u', vulnerable_versions: '<2.0.0' }
  const satisfies = (version, range) => range === '<2.0.0' && version.startsWith('1.')

  it('reports an advisory in the build only for an affected shipped version', () => {
    const audit = { shipped: [advisory], fixed: [advisory], tool: [advisory] }
    const shipped = new Map([
      ['shipped', new Set(['1.0.0', '2.0.0'])],
      ['fixed', new Set(['2.0.0'])],
    ])

    const { inBuild, others } = splitAdvisories(audit, shipped, satisfies)

    expect(inBuild).toEqual([{ name: 'shipped', versions: ['1.0.0'], ...advisory }])
    expect(others.map(({ name }) => name)).toEqual(['fixed', 'tool'])
  })
})
