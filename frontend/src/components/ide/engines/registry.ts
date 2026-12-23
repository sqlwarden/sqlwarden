import { cockroachdbEngine } from './cockroachdb'
import { mariadbEngine } from './mariadb'
import { mysqlEngine } from './mysql'
import { neonEngine } from './neon'
import { oracleEngine } from './oracle'
import { postgresEngine } from './postgres'
import { sqliteEngine } from './sqlite'
import { sqlServerEngine } from './sqlserver'
import { supabaseEngine } from './supabase'
import { tidbEngine } from './tidb'
import type { FrontendEngine } from './types'
import { yugabyteEngine } from './yugabyte'

export class UnsupportedFrontendEngineError extends Error {
  constructor(readonly driver: string) {
    super(`Unsupported frontend database driver: ${driver}`)
    this.name = 'UnsupportedFrontendEngineError'
  }
}

export const frontendEngines: readonly FrontendEngine[] = [
  postgresEngine,
  mysqlEngine,
  mariadbEngine,
  oracleEngine,
  sqliteEngine,
  sqlServerEngine,
  neonEngine,
  supabaseEngine,
  cockroachdbEngine,
  tidbEngine,
  yugabyteEngine,
]

const engineMap = new Map(frontendEngines.map((engine) => [engine.id, engine]))

const aliasMap = new Map(
  frontendEngines.flatMap((engine) =>
    (engine.driverAliases ?? []).map((alias) => [alias, engine] as const),
  ),
)

export function findFrontendEngine(driver: string): FrontendEngine | undefined {
  return engineMap.get(driver)
}

/** The backend engine id that serves capability endpoints for a connection's
 *  `driver` field. Unknown names pass through unchanged. */
export function backendEngineId(driver: string): string {
  const engine = engineMap.get(driver) ?? aliasMap.get(driver)
  return engine ? (engine.backendId ?? engine.id) : driver
}

export function getFrontendEngine(driver: string): FrontendEngine {
  const engine = findFrontendEngine(driver)
  if (!engine) throw new UnsupportedFrontendEngineError(driver)
  return engine
}

export function dialectFor(driver: string) {
  return getFrontendEngine(driver).dialect
}

export const connectableEngines = frontendEngines.filter(
  (engine): engine is FrontendEngine & { connection: NonNullable<FrontendEngine['connection']> } =>
    Boolean(engine.connection),
)
