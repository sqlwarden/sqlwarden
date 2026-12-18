import { MySQL, PostgreSQL, SQLite } from '@codemirror/lang-sql'
import { describe, expect, it } from 'vitest'
import {
  backendEngineId,
  connectableEngines,
  dialectFor,
  findFrontendEngine,
  frontendEngines,
  getFrontendEngine,
  UnsupportedFrontendEngineError,
} from './registry'

describe('frontend engine registry — oracle', () => {
  it('resolves the oracle engine', () => {
    expect(findFrontendEngine('oracle')?.label).toBe('Oracle')
  })

  it('exposes oracle as connectable', () => {
    expect(connectableEngines.some((engine) => engine.id === 'oracle')).toBe(true)
  })

  it('returns the oracle dialect', () => {
    expect(dialectFor('oracle').formatColumn('X')).toBe('"X"')
  })

  it('carries a manual-transaction warning for oracle', () => {
    expect(getFrontendEngine('oracle').manualTransactionWarning).toMatch(/DDL/)
  })
})

describe('frontend engine registry — sqlserver', () => {
  it('resolves the sqlserver engine', () => {
    expect(findFrontendEngine('sqlserver')?.label).toBe('SQL Server')
  })

  it('exposes sqlserver as connectable', () => {
    expect(connectableEngines.some((engine) => engine.id === 'sqlserver')).toBe(true)
  })

  it('returns the sqlserver dialect', () => {
    expect(dialectFor('sqlserver').formatColumn('UserId')).toBe('[UserId]')
  })
})

describe('frontend engine registry', () => {
  it('registers every bundled backend driver explicitly', () => {
    expect(frontendEngines.map((engine) => engine.id)).toEqual([
      'postgres',
      'mysql',
      'mariadb',
      'oracle',
      'sqlite',
      'sqlserver',
      'neon',
      'supabase',
      'cockroachdb',
      'tidb',
      'yugabyte',
    ])
    for (const engine of frontendEngines) {
      expect(engine.label).not.toBe('')
      expect(engine.dialect).toBeDefined()
      expect(engine.objectDetail).toBeDefined()
      expect(engine.diagram).toBeDefined()
    }
  })

  it('every engine supplies a CodeMirror editor dialect', () => {
    for (const engine of frontendEngines) {
      expect(engine.editorDialect, engine.id).toBeDefined()
    }
    expect(getFrontendEngine('postgres').editorDialect).toBe(PostgreSQL)
    expect(getFrontendEngine('mariadb').editorDialect).toBe(MySQL)
    expect(getFrontendEngine('sqlite').editorDialect).toBe(SQLite)
  })

  it('network engines declare a tls spec, sqlite does not', () => {
    const byId = Object.fromEntries(frontendEngines.map((e) => [e.id, e]))
    for (const id of [
      'postgres',
      'mysql',
      'mariadb',
      'oracle',
      'sqlserver',
      'neon',
      'supabase',
      'cockroachdb',
      'tidb',
      'yugabyte',
    ]) {
      expect(byId[id].tls, id).toBeDefined()
      expect(byId[id].tls!.modes.map((mode) => mode.value)).toEqual(
        expect.arrayContaining(['disable', 'require', 'verify-ca', 'verify-full']),
      )
    }
    expect(byId['sqlite'].tls).toBeUndefined()
  })

  it('every bundled engine declares backend semantic completion', () => {
    for (const engine of frontendEngines) {
      expect(engine.semanticCompletion, engine.id).toBe(true)
    }
  })

  it('network engines support SSH tunneling, sqlite does not', () => {
    const byId = Object.fromEntries(frontendEngines.map((e) => [e.id, e]))
    for (const id of [
      'postgres',
      'mysql',
      'mariadb',
      'oracle',
      'sqlserver',
      'neon',
      'supabase',
      'cockroachdb',
      'tidb',
      'yugabyte',
    ]) {
      expect(byId[id].sshTunnel, id).toBe(true)
    }
    expect(byId['sqlite'].sshTunnel).toBeFalsy()
  })

  it('only exposes drivers with connection forms as connectable', () => {
    expect(connectableEngines.map((engine) => engine.id)).toEqual([
      'postgres',
      'mysql',
      'mariadb',
      'oracle',
      'sqlite',
      'sqlserver',
      'neon',
      'supabase',
      'cockroachdb',
      'tidb',
      'yugabyte',
    ])
  })

  it('offers explicit strict and optional lookup APIs', () => {
    expect(findFrontendEngine('postgres')?.label).toBe('PostgreSQL')
    expect(dialectFor('postgres')).toBe(findFrontendEngine('postgres')?.dialect)
    expect(findFrontendEngine('unknown')).toBeUndefined()
    expect(() => getFrontendEngine('unknown')).toThrow(UnsupportedFrontendEngineError)
    expect(() => dialectFor('unknown')).toThrow(UnsupportedFrontendEngineError)
  })
})

describe('backendEngineId', () => {
  it.each([
    ['postgres', 'postgres'],
    ['postgresql', 'postgres'],
    ['mysql', 'mysql'],
    ['mariadb', 'mysql'],
    ['sqlite', 'sqlite'],
    ['sqlite3', 'sqlite'],
    ['unknown-db', 'unknown-db'],
    ['', ''],
  ])('maps driver %s to backend engine %s', (driver, expected) => {
    expect(backendEngineId(driver)).toBe(expected)
  })
})

describe('frontend engine registry — TLS modes', () => {
  const offersPrefer = (id: string) =>
    getFrontendEngine(id).tls?.modes.some((mode) => mode.value === 'prefer') ?? false

  it.each(['postgres', 'cockroachdb', 'neon', 'supabase', 'yugabyte'])(
    'offers prefer for the postgres-protocol engine %s',
    (id) => {
      expect(offersPrefer(id)).toBe(true)
    },
  )

  it.each(['mysql', 'mariadb', 'tidb', 'oracle', 'sqlserver'])(
    'does not offer prefer for %s',
    (id) => {
      expect(offersPrefer(id)).toBe(false)
    },
  )
})
