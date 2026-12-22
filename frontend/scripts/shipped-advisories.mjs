/**
 * Returns the npm package that a module file belongs to, or null for our own
 * source. For nested installs the innermost package wins.
 *
 * @param {string} file absolute path, possibly with a Vite query or \0 prefix
 * @returns {{ name: string, dir: string } | null}
 */
export function packageOf(file) {
  const path = file.replace(/^\0/, '').replace(/\?.*$/, '').replaceAll('\\', '/')
  const match = path.match(/^(.*\/node_modules\/((?:@[^/]+\/)?[^/]+))\//)
  return match ? { name: match[2], dir: match[1] } : null
}

/**
 * Splits the advisories of `bun audit --json` into those that affect a shipped
 * package version and all others.
 *
 * @param {Record<string, Array<{ severity: string, title: string, url: string, vulnerable_versions: string }>>} audit
 * @param {Map<string, Set<string>>} shipped versions by package name
 * @param {(version: string, range: string) => boolean} satisfies
 */
export function splitAdvisories(audit, shipped, satisfies) {
  const inBuild = []
  const others = []
  for (const [name, advisories] of Object.entries(audit)) {
    for (const advisory of advisories) {
      const versions = [...(shipped.get(name) ?? [])].filter((version) =>
        satisfies(version, advisory.vulnerable_versions),
      )
      if (versions.length > 0) inBuild.push({ name, versions, ...advisory })
      else others.push({ name, versions, ...advisory })
    }
  }
  return { inBuild, others }
}
