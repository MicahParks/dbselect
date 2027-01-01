# Development

How to build dbSelect from source, run it while you change it, and test it. To install dbSelect, use the installers
and package managers at [dbselect.app/download](https://dbselect.app/download). [`CONTRIBUTING.md`](CONTRIBUTING.md)
says how to send a change.

## Requirements

- Go, Node.js, [just](https://github.com/casey/just), and [buf](https://buf.build/) for `just gen`.
- Your own **Font Awesome Pro** and **Web Awesome Pro** subscriptions. The web UI is built from both, and Fonticons'
  terms keep their files out of this repository: put the registries' tokens in `~/.npmrc` (`frontend/.npmrc` maps the
  `@awesome.me` scope). Without them only the backend builds, and `go install` gives no working copy.
- Docker, for the development databases and the Linux and Windows installers.

Two database drivers come from forks with fixes not yet in a release, through `replace` in `go.mod`:
[go-ora](https://github.com/MicahParks/go-ora) and [clickhouse-go](https://github.com/MicahParks/clickhouse-go).

## Build and run

```sh
just install   # npm ci in every npm project
just build     # the SPA built and embedded, then bin/dbselect and bin/dbselect-dev
just desktop   # the desktop app around bin/dbselect
```

The desktop app talks to `bin/dbselect` over a pipe, and the binary opens no port except its MCP server's, which is off
until its settings turn it on. `bin/dbselect-dev`, built with `-tags devui`, also serves the screens to a browser at
`-ui` (`localhost:7431` by default), which development and the end-to-end tests use.

The installers are electron-builder's, around the binary cross-compiled for each platform, written to `desktop/dist/`:

```sh
just package-linux     # .deb and .rpm, x64 and arm64, in Docker
just package-windows   # NSIS installers, x64 and arm64, in Docker, self-signed when .env names a certificate
just package-mac       # .dmg and .zip, arm64 and x64, on macOS only
just package-mcpb      # the .mcpb bundle that adds the bridge to Claude Desktop
```

A build's version is the one in `desktop/package.json`, which `dbselect version` prints.

## Run in development

```sh
just dev            # the databases, the backend, and Vite; `just stop` stops all three
just db             # the disposable databases in Docker: every engine's, or PostgreSQL and those named (`just db mysql,oracle`)
just dev-backend    # a dev build on :7431; `just restart-backend` after Go changes
just dev-frontend   # Vite on :5179, proxying RPCs to :7431
just logs           # the tail of the backend's and Vite's logs
just gen            # regenerate the Protobuf code and the capability table
```

The backend reads and writes `.dev/config.json` (ignored by git), a config whose saved connections point at the
development database. Its MCP server listens on `localhost:7432` without a token, for an AI client in development:

```json
{
  "mcpEnabled": true,
  "mcpAuth": false,
  "connections": [
    {
      "name": "local",
      "url": "postgres://dbselect:dbselect@localhost:5433/dbselect",
      "mcp": "readOnly"
    }
  ]
}
```

`dev/seed.sql` fills the development database with a demo schema
(`docker compose exec -T postgres psql -U dbselect -d dbselect < dev/seed.sql`). The API is `proto/dbselect/v1/`.

## Testing

```sh
just test                 # Go and frontend unit tests; the integration tests skip without their databases
just lint                 # golangci-lint, deadcode, knip, jscpd, and the public-files check
just test-db mysql        # an engine's integration tests on each of its versions; no engine named, every engine's
just e2e                  # Playwright on the app's screens against the built binary, on PostgreSQL and SQLite
just e2e-engines mysql    # Playwright on an engine's own screens; no engine named, every engine's
just test-all             # every suite, before a release
```

Go integration tests read `DBSELECT_TEST_DATABASE_URL` and skip when it is unset. SSH tunnels are tested against an
in-process SSH server (`internal/sshtest`), so no `sshd` or real key is needed. A SQLite file on a server
is tested with the `sqlite3` on your `PATH`, or the one `DBSELECT_TEST_SQLITE3` names, and skipped without either.
Tests that wait on a lock or the disk run on an engine's newest and oldest version alone, unless
`DBSELECT_TEST_EVERY_VERSION` is set, as `just test-all` sets it.
