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

`make run` starts the backend. See [CONTRIBUTING.md](../CONTRIBUTING.md) for how to write tests and [the architecture document](../docs/sqlwarden-architecture.md) for the code structure.
