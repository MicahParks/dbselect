# Changelog

Every release of dbSelect, the newest first. [dbselect.app/releases](https://dbselect.app/releases) lists them too, and
dbSelect's update dialog shows what a new version brings.

## 1.0.1 - 2026-12-11

Fixes for ClickHouse® and Oracle®.

### Fixed

- ClickHouse: an `Enum` whose value names hold an escaped character no longer crashes dbSelect.
- ClickHouse: a user whose own `readonly` setting is on, as the stock `readonly` profile sets it, now connects.
- ClickHouse: on 25.6 and later, a `Dynamic` value past its column's `max_types`, or a `JSON` path past
  `max_dynamic_paths`, is shown instead of failing the query.
- ClickHouse: a named tuple keeps its fields' names when a name is quoted or holds an escape.
- Oracle: a `CLOB` or `BLOB` column with an `IS JSON` check is shown as its type, and a query's result shows such a
  `BLOB` as its JSON text.
- Oracle: a `FLOAT` column shows its type as `FLOAT`.
- Oracle: a NULL `BLOB` shows as NULL.

## 1.0.0 - 2026-12-09

The first release: a database client for 16 databases, with charts, dashboards, and an MCP server for AI agents.
