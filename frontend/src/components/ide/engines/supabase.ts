import { PostgreSQL } from '@codemirror/lang-sql'
import supabaseIcon from '#/assets/drivers/supabase.svg'
import { supabaseDriver } from '../connection-drivers/supabase'
import { postgresHooks } from '../object-detail/drivers/postgres'
import { postgresDialect } from './postgres/dialect'
import { postgresTlsSpec } from './tls'
import type { FrontendEngine } from './types'

export const supabaseEngine: FrontendEngine = {
  id: 'supabase',
  label: 'Supabase',
  brand: { icon: supabaseIcon, description: 'Postgres-based backend platform' },
  dialect: postgresDialect,
  editorDialect: PostgreSQL,
  objectDetail: postgresHooks,
  diagram: {},
  connection: supabaseDriver,
  tls: postgresTlsSpec,
  sshTunnel: true,
  semanticCompletion: true,
}
