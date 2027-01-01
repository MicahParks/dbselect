import { isAccess, isAccessPath } from "~/access/model";
import { openAccess } from "~/access/open";
import { meetTable, openDumps } from "~/dump/open";
import { isDataFiles, isDump, isFiles, openFileQuery } from "~/files/model";
import { connect } from "~/files/unlock";
import { RelationKind } from "~/gen/dbselect/v1/catalog_pb";
import { type Connection, Engine } from "~/gen/dbselect/v1/connection_pb";
import type { DataTable } from "~/gen/dbselect/v1/data_compare_pb";
import type { DataFile } from "~/gen/dbselect/v1/files_pb";
import { client, queryClient } from "~/lib/api";
import type { FileKind } from "~/lib/desktop";
import { catalogQuery, refreshSession } from "~/lib/session";
import { countOf } from "~/lib/text";
import { compareHref, compareTabId, type Comparison, type SourceFormat } from "~/workspace/store";
import { paired } from "./data-plan";
import { dataCompare, placeOf } from "./data-store";

/** FILES_SCHEMA is the one schema a connection of files has, each of them a table of it. */
export const FILES_SCHEMA = "main";

/** FileSides says which sides of a compare are files: one is only ever read, so nothing is written to it. */
export interface FileSides {
  source: boolean;
  target: boolean;
  /** tables says that a dump or a backup is among them, whose tables are then what is compared. */
  tables?: boolean;
}

/** fileSides are the sides of a compare. A dump or a backup is one beside another file, and a database's equal beside a table. */
export function fileSides(source: Connection | undefined, target: Connection): FileSides {
  if (source && isFiles(source) && isFiles(target)) {
    return { source: true, target: true, tables: isDump(source) || isDump(target) };
  }
  return { source: source !== undefined && isDataFiles(source), target: isFiles(target) };
}

/** Place is one table, or one file, of an open connection. */
export interface Place {
  connectionId: string;
  schema: string;
  table: string;
}

/** comparePair is the address of a compare of one table or file with one other, their pair set for it to show. */
export function comparePair(target: Place, source: Place): string {
  const comparison: Comparison = {
    source: source.connectionId === target.connectionId ? "" : source.connectionId,
    sourceSchema: source.schema,
    targetSchema: target.schema,
    view: "data",
    table: target.table,
    sourceTable: source.table,
  };
  const store = dataCompare(
    placeOf(target.connectionId, compareTabId(comparison), comparison.table),
  );
  const held = store.snapshot().narrowing[target.table];
  if (held?.source !== source.table && !store.syncing) {
    store.clear();
    store.set({
      narrowing: paired({}, target.table, source.table),
      included: {},
      folds: [target.table],
    });
  }
  return compareHref(target.connectionId, comparison);
}

/** compareFiles is the address of a compare of one file of a connection with another of them, the first at first. */
export function compareFiles(connectionId: string, file: string, files: readonly string[]): string {
  const place = (table: string) => ({ connectionId, schema: FILES_SCHEMA, table });
  const other = files.find((name) => name !== file);
  return other === undefined
    ? compareHref(connectionId, {
        source: "",
        sourceSchema: FILES_SCHEMA,
        targetSchema: FILES_SCHEMA,
        view: "data",
      })
    : comparePair(place(other), place(file));
}

/** MOST_ASKED is how many of a workbook's sheets are asked what they are. */
const MOST_ASKED = 100;

/** sheetOf is the sheet of a workbook that is compared: one exported to be edited, and of several the one shown last. */
async function sheetOf(connectionId: string, sheets: readonly { name: string }[]): Promise<string> {
  const files = await Promise.all(
    sheets
      .slice(0, MOST_ASKED)
      .map((s) => queryClient.fetchQuery(openFileQuery(connectionId, s.name))),
  );
  const facts = files.map((f) => f?.sheetFacts);
  const shown = facts.findIndex((f) => f?.active);
  const at = facts[shown]?.exported ? shown : facts.findIndex((f) => f?.exported);
  return (sheets[at < 0 ? shown : at] ?? sheets[0]!).name;
}

async function fileAt(connectionId: string, path: string): Promise<Place | undefined> {
  const { schemas } = await queryClient.fetchQuery(catalogQuery(connectionId, false));
  for (const schema of schemas) {
    const [first, ...rest] = schema.relations.filter((r) => r.comment === path);
    if (first) {
      const table = rest.length === 0 ? first.name : await sheetOf(connectionId, [first, ...rest]);
      return { connectionId, schema: schema.name, table };
    }
  }
  return undefined;
}

/**
 * compareWithFile is the address of a compare of a table with the file at a path, which is opened as a connection
 * of its own where none of those open has it.
 */
export async function compareWithFile(
  target: Place,
  path: string,
  connections: readonly Connection[],
): Promise<string> {
  if (isAccessPath(path)) {
    const open = connections.find((c) => isAccess(c) && c.file === path);
    return compareWithNamesake(target, path, open, openAccess, accessTable);
  }
  const { paths } = await client.findDumps({ paths: [path] });
  if (paths.length > 0) {
    const open = connections.find((c) => isDump(c) && c.files?.files[0]?.path === path);
    return compareWithNamesake(target, path, open, openDumps, meetTable);
  }
  for (const connection of connections.filter(isDataFiles)) {
    const found = await fileAt(connection.id, path);
    if (found) {
      return comparePair(target, found);
    }
  }
  const { connection, unopenedFiles } = await connect({
    source: {
      case: "fields",
      value: {
        engine: Engine.FILES,
        target: { case: "files", value: { files: [{ path } as DataFile] } },
      },
    },
  });
  await refreshSession();
  const opened =
    connection && (await fileAt(connection.id, connection.files?.files[0]?.path ?? path));
  if (!opened) {
    throw new Error(unopenedFiles[0]?.reason || `${path} could not be opened`);
  }
  return comparePair(target, opened);
}

/** accessTable is an Access database's table of a name, whatever its case. */
async function accessTable(connectionId: string, name: string) {
  const { schemas } = await queryClient.fetchQuery(catalogQuery(connectionId, false));
  const tables = schemas.flatMap((s) =>
    s.relations.filter((r) => r.kind === RelationKind.TABLE).map((r) => ({ ...r, schema: s.name })),
  );
  return (
    tables.find((t) => t.name === name) ??
    tables.find((t) => t.name.toLowerCase() === name.toLowerCase())
  );
}

/**
 * compareWithNamesake compares a table with the one of its name in a dump or an Access database, which is opened
 * where it is not.
 */
async function compareWithNamesake(
  target: Place,
  path: string,
  open: Connection | undefined,
  opens: typeof openDumps,
  meet: typeof meetTable,
): Promise<string> {
  const { opened, refused } = open ? { opened: open, refused: [] } : await opens([path]);
  if (!opened) {
    throw new Error(refused[0]?.reason || `${path} could not be opened`);
  }
  const met = await meet(opened.id, target.table, target.schema);
  if (!met) {
    throw new Error(`${fileName(path)} is open, and has no table named ${target.table}`);
  }
  return comparePair(target, { connectionId: opened.id, schema: met.schema, table: met.name });
}

/** countPairs counts what is compared: tables, or pairs of files. */
export function countPairs(count: number, files: FileSides): string {
  if (!files.target) {
    return countOf(count, "table");
  }
  return files.tables
    ? countOf(count, "pair of tables", "pairs of tables")
    : countOf(count, "pair of files", "pairs of files");
}

/** sidesOf are the names a pair's two sides are told apart by. */
export function sidesOf(table: DataTable, files: FileSides): { source: string; target: string } {
  if (files.source !== files.target) {
    return files.source
      ? { source: "the file", target: "the table" }
      : { source: "the table", target: "the file" };
  }
  return table.source === table.target
    ? { source: "the source", target: "the target" }
    : { source: table.source, target: table.target };
}

/** A SourceKind is one kind of file a compare may have on a side. */
export interface SourceKind {
  format: SourceFormat;
  /** label names the language or the format, noun a file of it as a side shows it, and item it in the picker. */
  label: string;
  noun: string;
  item: string;
  extensions: string[];
  /** pick is the OS file dialog's kind. */
  pick: FileKind;
  /** target is a kind that may be the target too, which the compare writes a migration for and applies nothing to. */
  target: boolean;
  /** whole is a kind that holds all of a schema, so what it lacks is a drop. */
  whole: boolean;
}

/** sourceKinds are the files a compare reads. */
export const sourceKinds: SourceKind[] = [
  {
    format: "dbml",
    label: "DBML",
    noun: "DBML file",
    item: "A DBML file…",
    extensions: [".dbml"],
    pick: "dbml",
    target: false,
    whole: false,
  },
  {
    format: "snapshot",
    label: "a schema snapshot",
    noun: "schema snapshot",
    item: "A schema snapshot…",
    extensions: [".schema.json"],
    pick: "snapshot",
    target: true,
    whole: true,
  },
];

export function sourceKind(format: SourceFormat): SourceKind {
  return sourceKinds.find((k) => k.format === format) ?? sourceKinds[0]!;
}

/** SourceFile is the file a compare's source is: its kind, its path, its name, and which of its schemas is picked. */
export interface SourceFile {
  kind: SourceKind;
  path: string;
  name: string;
  schema?: string;
}

/** fileName is the last part of a path of any system. */
export function fileName(path: string): string {
  return path.split(/[\\/]/).pop() || path;
}

/** sourceFile is the file a comparison names, or nothing where its source is a schema. */
export function sourceFile(c: Pick<Comparison, "file">): SourceFile | undefined {
  return c.file === undefined
    ? undefined
    : {
        kind: sourceKind(c.file.format),
        path: c.file.path,
        name: fileName(c.file.path),
        schema: c.file.schema,
      };
}

/** snapshotFile is the schema snapshot at a path. */
export function snapshotFile(path: string): SourceFile {
  return { kind: sourceKind("snapshot"), path, name: fileName(path) };
}

/** FileComparison is a compare whose target is a schema snapshot, and whose source is another or an open connection's schema. */
export interface FileComparison {
  /** target is the snapshot's path, and file the source's, empty where it is a schema. */
  target: string;
  file: string;
  source: string;
  sourceSchema: string;
}

/**
 * fileCompareHref is a compare with a file as its target, which is of no connection's workspace: two files are
 * compared with nothing open.
 */
export function fileCompareHref(c: FileComparison): string {
  const query = new URLSearchParams();
  for (const [key, value] of [
    ["target", c.target],
    ["snapshot", c.file],
    ["source", c.file === "" ? c.source : ""],
    ["from", c.file === "" ? c.sourceSchema : ""],
  ] as const) {
    if (value !== "") {
      query.set(key, value);
    }
  }
  const text = query.toString();
  return `/compare${text === "" ? "" : `?${text}`}`;
}

/** fileComparisonOf is the comparison the query of a compare of files names. */
export function fileComparisonOf(search: string): FileComparison {
  const query = new URLSearchParams(search);
  const file = query.get("snapshot") ?? "";
  return {
    target: query.get("target") ?? "",
    file,
    source: file === "" ? (query.get("source") ?? "") : "",
    sourceSchema: file === "" ? (query.get("from") ?? "") : "",
  };
}
