import { PostgreSQL } from '@codemirror/lang-sql'
import postgresIcon from '#/assets/drivers/postgresql.svg'
import { postgresDriver } from '../connection-drivers/postgres'
import { postgresHooks } from '../object-detail/drivers/postgres'
import { postgresDialect } from './postgres/dialect'
import { postgresTlsSpec } from './tls'
import type { FrontendEngine } from './types'

export const postgresEngine: FrontendEngine = {
  id: 'postgres',
  label: 'PostgreSQL',
  driverAliases: ['postgresql'],
  brand: { icon: postgresIcon, description: 'Open-source relational database' },
  dialect: postgresDialect,
  editorDialect: PostgreSQL,
  objectDetail: postgresHooks,
  diagram: {},
  connection: postgresDriver,
  tls: postgresTlsSpec,
  sshTunnel: true,
  semanticCompletion: true,
}
