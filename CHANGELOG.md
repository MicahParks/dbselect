# Changelog

Every release of dbSelect, the newest first. [dbselect.app/releases](https://dbselect.app/releases) lists them too, and
dbSelect's update dialog shows what a new version brings.
## 1.1.0 - 2026-12-14

Export every row of a query to a file, a plan view with a flame graph and comparisons, colored connections that
confirm writes, and lock waits that name what blocks them.

### New

- Export all rows to file streams a query's whole result to CSV, JSON, or `INSERT` statements, past the rows kept, with
  progress and Cancel. A cancelled or failed export leaves no file.
- A plan's Flame graph shows where the time goes, and Compare sets a plan beside an earlier one of the same query tab,
  with what changed.
- A plan step shows what it read, what it read from disk, its memory, and what it wrote to disk, and marks a spill, a
  read mostly from disk, or a misestimate.
- A saved connection takes a color, drawn as a band across the top of its window.
- Confirm writes, on a saved connection, asks before anything that may write runs on it, and shows what will run. AI
  clients are not affected.
- Server activity names the sessions a waiting session waits for, on PostgreSQL®, MySQL, MariaDB®, SQL Server, and
  Oracle®, with the sessions that block the rest first.

### Improved

- A query that only reads stops at Rows kept from a query, 10,000 at first, and shows "10,000+ rows". Count all reads
  it to its end.
- Large results arrive in seconds and take a fraction of the memory.
- A typed `EXPLAIN` draws the plan tree, as Explain does.
- Once a table's count is exact, its last pages load as fast as its first. The pager marks an estimated count with `~`.
- Completion offers the tables of every schema, inserted with the schema's name.

### Fixed

- A table's pages no longer repeat or skip rows when no sort is chosen, and rows that tie in a sort keep their places
  from page to page.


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
