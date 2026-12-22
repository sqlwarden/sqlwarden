// Checks the known vulnerabilities of the frontend packages. Fails only when an
// affected package version is part of the web app we ship, and lists the rest.
//
// The shipped packages come from real production builds of both editions, not
// from `dependencies`: that list also holds build tools, and a devDependency
// such as shadcn can still ship CSS.
//
// Run via: bun run audit:shipped

import { spawnSync, semver } from 'bun'
import { appendFileSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build } from 'vite'
import { packageOf, splitAdvisories } from './shipped-advisories.mjs'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..')

/** Builds one edition and returns every file that contributed to its output. */
async function shippedFiles(edition) {
  const files = new Set()
  const outDir = mkdtempSync(join(tmpdir(), 'sqlwarden-audit-'))
  process.env.SQLWARDEN_EDITION = edition
  try {
    await build({
      root,
      logLevel: 'error',
      build: { outDir, emptyOutDir: true },
      plugins: [
        {
          name: 'collect-shipped-files',
          generateBundle(_options, bundle) {
            for (const output of Object.values(bundle)) {
              for (const [id, module] of Object.entries(output.modules ?? {})) {
                // Stylesheets render no JavaScript, but they do ship.
                if (module.renderedLength > 0 || /\.css($|\?)/.test(id)) files.add(id)
              }
            }
            // Tailwind inlines CSS `@import`s itself and only registers the
            // imported files as watch files.
            for (const id of this.getWatchFiles()) if (id.endsWith('.css')) files.add(id)
          },
        },
      ],
    })
  } finally {
    rmSync(outDir, { recursive: true, force: true })
  }
  return files
}

function auditAdvisories() {
  // `bun audit` exits with 1 both for findings and for errors, so the output
  // decides: anything but JSON is a failed audit, not a clean one.
  const { stdout, stderr } = spawnSync(['bun', 'audit', '--json'], { cwd: root })
  try {
    return JSON.parse(stdout.toString())
  } catch {
    throw new Error(`bun audit returned no report: ${stderr.toString() || stdout.toString()}`)
  }
}

function section(title, advisories) {
  const lines = advisories.map(
    ({ name, versions, severity, title: summary, url }) =>
      `- **${severity}** ${[name, ...versions].join(' ')}: ${summary} (${url})`,
  )
  return `### ${title}: ${advisories.length}\n\n${lines.join('\n')}\n`
}

const shipped = new Map()
for (const edition of ['community', 'enterprise']) {
  for (const file of await shippedFiles(edition)) {
    const pkg = packageOf(file)
    if (!pkg) continue
    const { version } = JSON.parse(readFileSync(join(pkg.dir, 'package.json'), 'utf8'))
    shipped.set(pkg.name, (shipped.get(pkg.name) ?? new Set()).add(version))
  }
}
if (!shipped.has('react')) throw new Error('No packages found in the production build.')

const { inBuild, others } = splitAdvisories(auditAdvisories(), shipped, semver.satisfies)
const report = [
  `## Frontend packages: ${shipped.size} in the production build\n`,
  section('Vulnerable, in the production build', inBuild),
  section('Vulnerable, only in development and test tools', others),
].join('\n')
console.log(report)
if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, report)
if (process.argv.includes('--list')) {
  for (const [name, versions] of [...shipped].sort(([a], [b]) => (a < b ? -1 : 1))) {
    console.log(`${name}@${[...versions].join(', ')}`)
  }
}
process.exitCode = inBuild.length > 0 ? 1 : 0
