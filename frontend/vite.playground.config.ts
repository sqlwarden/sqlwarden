import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'
import tsconfigPaths from 'vite-tsconfig-paths'

const fromFrontend = (path: string) => fileURLToPath(new URL(path, import.meta.url))

export default defineConfig(({ command, isPreview }) => {
  if (command !== 'serve' || isPreview) {
    throw new Error('The component playground is development-only. Use bun run playground.')
  }

  return {
    root: fromFrontend('./playground'),
    publicDir: fromFrontend('./public'),
    cacheDir: fromFrontend('./node_modules/.vite-playground'),
    plugins: [
      tsconfigPaths({ root: fromFrontend('./'), projects: ['tsconfig.json'] }),
      tailwindcss(),
      react(),
    ],
    server: {
      fs: { allow: [fromFrontend('./')] },
    },
  }
})
