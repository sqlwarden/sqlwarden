import { SQLite } from '@codemirror/lang-sql'
import sqliteIcon from '#/assets/drivers/sqlite.svg'
import { sqliteDriver } from '../connection-drivers/sqlite'
import { sqliteHooks } from '../object-detail/drivers/sqlite'
import { sqliteDialect } from './sqlite/dialect'
import type { FrontendEngine } from './types'

export const sqliteEngine: FrontendEngine = {
  id: 'sqlite',
  label: 'SQLite',
  driverAliases: ['sqlite3'],
  brand: { icon: sqliteIcon, description: 'Embedded relational database' },
  dialect: sqliteDialect,
  editorDialect: SQLite,
  objectDetail: sqliteHooks,
  diagram: {},
  connection: sqliteDriver,
  semanticCompletion: true,
}
