import type { EngineTlsSpec } from './types'

export const standardTlsSpec: EngineTlsSpec = {
  modes: [
    { value: 'disable', label: 'Disable' },
    { value: 'require', label: 'Require (no verification)' },
    { value: 'verify-ca', label: 'Verify CA' },
    { value: 'verify-full', label: 'Verify full' },
  ],
  caBundle: true,
  clientCert: true,
  serverName: true,
}

// PostgreSQL-protocol engines also accept prefer, which tries TLS and falls
// back to a plaintext connection when the server refuses it.
export const postgresTlsSpec: EngineTlsSpec = {
  ...standardTlsSpec,
  modes: [
    standardTlsSpec.modes[0],
    { value: 'prefer', label: 'Prefer (no verification, plaintext fallback)' },
    ...standardTlsSpec.modes.slice(1),
  ],
}
