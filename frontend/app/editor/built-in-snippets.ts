import { Engine } from "~/gen/dbselect/v1/connection_pb";
import type { Snippet } from "~/gen/dbselect/v1/snippet_pb";

/** OfferedSnippet is a snippet as the editor offers it: letters that become sql, whose places are ${name}. */
export interface OfferedSnippet {
  letters: string;
  name: string;
  sql: string;
  /** own is one the customer wrote. */
  own: boolean;
}

const columns = {
  letters: "sel",
  name: "Select columns",
  sql: "SELECT ${columns} FROM ${table} WHERE ${condition};",
};
const rows = {
  letters: "ssf",
  name: "Select the first rows",
  sql: "SELECT * FROM ${table} LIMIT ${100};",
};
const count = { letters: "cnt", name: "Count rows", sql: "SELECT COUNT(*) FROM ${table};" };
const insert = {
  letters: "ins",
  name: "Insert a row",
  sql: "INSERT INTO ${table} (${columns}) VALUES (${values});",
};
const update = {
  letters: "upd",
  name: "Update rows",
  sql: "UPDATE ${table} SET ${column} = ${value} WHERE ${condition};",
};
const remove = {
  letters: "del",
  name: "Delete rows",
  sql: "DELETE FROM ${table} WHERE ${condition};",
};
const cte = {
  letters: "cte",
  name: "Common table expression",
  sql: "WITH ${name} AS (\n  ${query}\n)\nSELECT * FROM ${name};",
};

/** plainSnippets are the built-in snippets in the form most databases take. */
export const plainSnippets: readonly Omit<OfferedSnippet, "own">[] = [
  columns,
  rows,
  count,
  insert,
  update,
  remove,
  cte,
];

const fetchRows = { ...rows, sql: "SELECT * FROM ${table} FETCH FIRST ${100} ROWS ONLY;" };

function formsOf(engine: Engine): readonly Omit<OfferedSnippet, "own">[] {
  switch (engine) {
    case Engine.MONGODB:
    case Engine.REDIS:
    case Engine.VALKEY:
      return [];
    case Engine.SQLSERVER:
      return plainSnippets.map((s) =>
        s === rows ? { ...rows, sql: "SELECT TOP (${100}) * FROM ${table};" } : s,
      );
    case Engine.ORACLE:
    case Engine.FIREBIRD:
      return plainSnippets.map((s) => (s === rows ? fetchRows : s));
    case Engine.CLICKHOUSE:
      return plainSnippets.map((s) =>
        s === update
          ? {
              ...update,
              sql: "ALTER TABLE ${table} UPDATE ${column} = ${value} WHERE ${condition};",
            }
          : s,
      );
    // PartiQL on DynamoDB has no LIMIT, no COUNT, and no WITH, and inserts one item.
    case Engine.DYNAMODB:
      return [
        columns,
        { ...insert, sql: "INSERT INTO ${table} VALUE {'${key}': ${value}};" },
        update,
        remove,
      ];
    // Their SQL only reads.
    case Engine.ELASTICSEARCH:
    case Engine.OPENSEARCH:
      return [columns, rows, count];
  }
  return plainSnippets;
}

/** builtInSnippets are the snippets dbSelect comes with, as an engine's SQL takes them. */
export function builtInSnippets(engine: Engine): OfferedSnippet[] {
  return formsOf(engine).map((s) => ({ ...s, own: false }));
}

/** offeredOn is a snippet offered on an engine: one narrowed to no engine is on every one that speaks SQL. */
function offeredOn(snippet: Snippet, engine: Engine): boolean {
  return snippet.engines.length === 0 || snippet.engines.includes(engine);
}

/**
 * offeredSnippets are what the editor offers on an engine: the customer's own, then the built-in ones that are not
 * turned off and whose letters none of the customer's offered there takes.
 */
export function offeredSnippets(
  engine: Engine,
  own: readonly Snippet[],
  off: readonly string[],
): OfferedSnippet[] {
  const mine = own
    .filter((s) => offeredOn(s, engine))
    .map((s) => ({ letters: s.letters, name: s.name || s.letters, sql: s.sql, own: true }));
  const taken = new Set([...mine.map((s) => s.letters), ...off].map((l) => l.toLowerCase()));
  return [...mine, ...builtInSnippets(engine).filter((s) => !taken.has(s.letters.toLowerCase()))];
}
