# dbSelect

A desktop database client for developers who work across many databases. Browse and edit tables, write SQL, chart
results onto dashboards, and let your AI coding agent query the connections you allow through dbSelect's built-in
[MCP](https://modelcontextprotocol.io) server.

[Website](https://dbselect.app) · [Download](https://dbselect.app/download) · [Docs](https://dbselect.app/docs) ·
[Pricing](https://dbselect.app/pricing) · [Changelog](CHANGELOG.md) · [License](LICENSE.md)

## What it is

- **Platforms**: Linux®, macOS, and Windows, on x64 and ARM64. [dbselect.app/download](https://dbselect.app/download)
  has the installers and the package managers that bring each new version.
- **Databases**: PostgreSQL®, MySQL, MariaDB®, SQLite, SQL Server, Oracle®, ClickHouse®, Trino, Firebird, CockroachDB,
  MongoDB®, DynamoDB, Redis®, Valkey®, Elasticsearch, and OpenSearch. The
  [capability table](https://dbselect.app/docs/capabilities) shows what works on each one and the versions it is
  tested on.
- **Files**: CSV, Excel (`.xlsx`, `.xlsb`, `.xls`), OpenDocument (`.ods`), JSON, dBASE, and Access files, opened
  read-only: sorted, filtered, searched, joined with SQL, and compared with a table or another file. An Access database
  is converted to another database, too.
- **Features**: a SQL editor, tables, import and export, schema editing with ER diagrams and schema compare, data
  compare and sync between two databases, charts and dashboards, query plans, server activity, and dump and restore.
  It connects through SSH tunnels, TLS, and Kerberos, and keeps passwords in your OS keyring. Read
  [the docs](https://dbselect.app/docs) to learn if your use case is covered.
- **AI agents**: any MCP client can list tables, run SQL, and draw charts, but only on the saved connections you turn
  on, each read-only or read and write. No model runs inside dbSelect, and it sends nothing to an AI provider.
- **Network**: dbSelect listens only on your machine, and connects only to the databases and SSH hosts you name and to
  dbselect.app. On first start it asks which of three things to allow there, each off until you turn it on: crash
  reports and daily usage counts, which carry no SQL, values, connection details, or license key, and which you can
  inspect before they are sent; and an update check, which downloads the list of versions once a day and sends nothing
  about you. A bug report or feature request goes only when you send it. dbSelect works with no network at all: a
  license key is verified on your machine. The [privacy page](https://dbselect.app/docs/privacy) lists exactly what
  each one sends.

## License

dbSelect is source-available, not open source. It's free if you are covered by one of these
[PolyForm](https://polyformproject.org) licenses:

- **[Noncommercial 1.0.0](LICENSES/PolyForm-Noncommercial-1.0.0.md)**: personal use with no commercial purpose
  (hobby projects, study, research), and charities, schools, public research, public safety and health
  organizations, environmental groups, and government, at any size.
- **[Free Trial 1.0.0](LICENSES/LicenseRef-PolyForm-Free-Trial-1.0.0.md)**: evaluating it, for up to 31 days.

Any other use, such as work at a business of any size, freelancing included, needs a
[license key from dbselect.app](https://dbselect.app/pricing). A key never expires and includes a year of updates, and
grants the [Hypoxia Commercial License 1.0.0](LICENSES/LicenseRef-Hypoxia-Commercial-1.0.0.md). dbSelect asks which
license you use on its first start.

The apps Hypoxia builds and distributes are also covered by the
[Hypoxia Builds License 1.0.0](LICENSES/LicenseRef-Hypoxia-Builds-1.0.0.md). It lets you install, run, and copy them,
but not modify them. To make changes, modify the source code and build dbSelect yourself. See
[`LICENSE.md`](LICENSE.md) for details; the license texts themselves are what govern.

## Contributing

- **Bugs and ideas**: open an issue, choose **Report a bug** or **Request a feature** in dbSelect's menu, or write to
  [dbselect.app/support](https://dbselect.app/support).
- **Pull requests** are welcome. Before your first is merged, sign the Hypoxia Contributor License Agreement
  ([`CLA.md`](CLA.md)) through [CLA Assistant](https://cla-assistant.io/MicahParks/dbselect), which also asks in the
  pull request: you keep the copyright in your work, and Hypoxia may ship it under dbSelect's licenses, free and paid.
- **Building from source** needs your own **Font Awesome Pro** and **Web Awesome Pro** subscriptions: their license
  keeps their files out of this repository.

[`CONTRIBUTING.md`](CONTRIBUTING.md) has the steps for a pull request, and [`DEVELOPMENT.md`](DEVELOPMENT.md) covers
building, running, and testing dbSelect.

## Security

Report a vulnerability privately, through
[private vulnerability reporting](https://github.com/MicahParks/dbselect/security/advisories/new) or to
support@hypoxia.dev, never in a public issue ([`SECURITY.md`](SECURITY.md)).
