import { readdirSync, readFileSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const srcDir = join(dirname(fileURLToPath(import.meta.url)), '..', '..')
const guardedDirs = ['routes', 'components']
const rawClientSpecifier = /['"](#\/lib\/api\/client|(?:\.\.?\/)+(?:lib\/)?api\/client)['"]/

function sourceFiles(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = join(dir, entry.name)
    if (entry.isDirectory()) return sourceFiles(path)
    return /\.(ts|tsx)$/.test(entry.name) ? [path] : []
  })
}

describe('raw API client boundary', () => {
  it('keeps routes and components off the raw API client', () => {
    const offenders = guardedDirs
      .flatMap((dir) => sourceFiles(join(srcDir, dir)))
      .filter((file) => rawClientSpecifier.test(readFileSync(file, 'utf-8')))
      .map((file) => relative(srcDir, file))

    expect(offenders).toEqual([])
  })
})
