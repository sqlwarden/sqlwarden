/// <reference types="vitest/config" />
import { defineConfig } from 'vite'
import { devtools } from '@tanstack/devtools-vite'
import tsconfigPaths from 'vite-tsconfig-paths'

import { tanstackRouter } from '@tanstack/router-plugin/vite'

import viteReact from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { fileURLToPath, URL } from 'node:url'

const editionEntry =
  process.env.SQLWARDEN_EDITION === 'enterprise'
    ? './src/enterprise/index.ts'
    : './src/edition/community.ts'

const config = defineConfig({
  resolve: {
    alias: {
      '@edition': fileURLToPath(new URL(editionEntry, import.meta.url)),
    },
  },
  plugins: [
    {
      name: 'exclude-playground',
      apply: 'build',
      generateBundle() {
        const playground = fileURLToPath(new URL('./playground/', import.meta.url))
        // Tailwind and CSS imports can register input files outside the JS graph.
        for (const id of [...this.getModuleIds(), ...this.getWatchFiles()]) {
          if (id.startsWith(playground)) {
            this.error(`Development playground input in production build: ${id}`)
          }
        }
      },
    },
    devtools(),
    tsconfigPaths({ projects: ['./tsconfig.json'] }),
    tailwindcss(),
    tanstackRouter({
      target: 'react',
      autoCodeSplitting: true,
      routeFileIgnorePattern: '\\.test\\.tsx$',
    }),
    viteReact(),
  ],
  build: {
    outDir: '../assets/static',
    emptyOutDir: true,
  },
  server: {
    proxy: {
      '/api': {
        target: 'http://localhost:6020',
        changeOrigin: true,
      },
    },
  },
  test: {
    environment: 'jsdom',
    // Node's built-in localStorage is undefined without a storage file, and
    // Vitest then does not install the working jsdom one. Node 25 and newer
    // enable it by default.
    execArgv: ['--no-experimental-webstorage'],
    // Tests wait for conditions, not for time. This limit only stops a hung
    // test: long form tests need several seconds of CPU time on a busy machine.
    testTimeout: 30_000,
    setupFiles: ['./src/test/setup.ts'],
    restoreMocks: true,
    // restoreMocks only restores spies; mockReset also returns every vi.fn() to
    // its original implementation, so mocks do not leak between tests.
    mockReset: true,
    coverage: {
      provider: 'v8',
      reporter: ['text', 'json-summary', 'html'],
      include: ['src/**/*.{ts,tsx}'],
      exclude: [
        'src/**/*.test.{ts,tsx}',
        'src/test/**',
        'src/routeTree.gen.ts',
        'src/main.tsx',
        'src/components/ui/**',
      ],
    },
  },
})

export default config
