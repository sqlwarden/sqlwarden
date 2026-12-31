# SQLWarden frontend

The React app that the SQLWarden server embeds. It needs Node.js 24 (version in [`.nvmrc`](../.nvmrc)) and Bun 1.3.10.

Run these commands from the repository root:

| Command                   | Purpose                                                                                       |
| ------------------------- | --------------------------------------------------------------------------------------------- |
| `make frontend/install`   | Install the packages                                                                          |
| `make frontend/dev`       | Start the development server on port 3000; it sends `/api` requests to a backend on port 6020 |
| `make frontend/test`      | Run the tests                                                                                 |
| `make frontend/format`    | Format the source files                                                                       |
| `make frontend/lint`      | Check the lint rules                                                                          |
| `make frontend/typecheck` | Check the types                                                                               |
| `make frontend/build`     | Build the app into `assets/static`                                                            |

## Component playground

From `frontend/`, run `bun run playground` and open the URL Vite prints (port 3001 by default). The playground uses the product styles, aliases, and local public assets without starting the app router or proxying API requests. Use example data rather than a running backend.

Use **Pages** to compare the design systems on the same sample data (`/#home`; the sign-in pages have their own **Design**, **Background**, and **Form** choices), preview sign-in (`/#login`, and `/#login-org` for one organization's own page), or walk through simulated first-time setup (`/#signup`). On the sign-in pages, **Organizations**, **It allows**, and **Browser remembers** switch between the ways an instance can be set up. None of them create an account or send credentials. `/#map` shows where each page lives and what exists today. `/#connections` opens the workspace Connections page; use **In a workspace** to compare the two sidebar behaviors and **Page state** for its empty, loading, error, and view-only states. `/#access` and `/#roles` share one working sample access model, so giving or taking away access updates every page. On the member, team, access, and role pages, **Sign-in** switches between an invite-only organization, one with about 2,400 people synced from a directory, and one whose sync is failing. On `/#connections`, `/#environments`, and `/#sessions`, **Data** switches between a small workspace and one with 320 connections, 24 environments, and about 200 database sessions. `/#approve` is the screen an app opens to ask for access; use **Request**, **Agents**, and **Connections** for its other states. Other destinations show a placeholder.

Keep examples and experimental assets under `frontend/playground/`, not `src/` or `public/`. The standalone entry mounts the default export from `playground/Playground.tsx`. Typecheck, ESLint, and Prettier cover this directory. The normal production build still uses the app entry and public directory, and Tailwind scans the examples only through the playground stylesheet. The production build fails if playground inputs enter the build graph.

## Backend and contributing

`make run` starts the backend. See [CONTRIBUTING.md](../CONTRIBUTING.md) for how to write tests and [the architecture document](../docs/sqlwarden-architecture.md) for the code structure.
