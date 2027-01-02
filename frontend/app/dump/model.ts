import { queryOptions, useQuery } from "@tanstack/react-query";

import { judging, sentence } from "~/backup/words";
import { wordOf } from "~/files/kinds";
import { fileName, isDump } from "~/files/model";
import { type Connection, Engine } from "~/gen/dbselect/v1/connection_pb";
import { type Dump, DumpState, type DumpTable, DumpTableState } from "~/gen/dbselect/v1/dump_pb";
import { client } from "~/lib/api";
import { engineName } from "~/lib/engine";
import { countOf, formatBytes, formatCount, listOf } from "~/lib/text";

/** kindOf is what a connection is to, in a word: its engine, or that it is a dump. */
export function kindOf(connection: Connection): string {
  if (!isDump(connection)) {
    return engineName(connection.engine);
  }
  return wordOf(connection) === "backup" ? "Backup" : "Dump";
}

/** notWritten is why nothing of a dump is edited. */
export function notWritten(of: Connection | Dump | undefined): string {
  return `A ${wordOf(of)} is a file. Nothing in it is changed here.`;
}

/** Standing is where the read through a dump has left one of its tables. */
export type Standing =
  | "whole"
  | "listed"
  | "reading"
  | "stopped"
  | "unreached"
  | "cut"
  | "missing"
  | "no-rows"
  | "refused";

export function standingOf(dump: Dump, table: DumpTable): Standing {
  switch (table.state) {
    case DumpTableState.READING:
      return dump.state === DumpState.STOPPED ? "stopped" : "reading";
    case DumpTableState.NOT_REACHED:
      return "unreached";
    case DumpTableState.LISTED:
      return "listed";
    case DumpTableState.CUT:
      return "cut";
    case DumpTableState.MISSING:
      return "missing";
    case DumpTableState.NO_ROWS:
      return "no-rows";
    case DumpTableState.REFUSED:
      return "refused";
  }
  return "whole";
}

/** isBroken reports a dump that ends before its tool ended it, or that could not be read to its end. */
export function isBroken(dump: Dump): boolean {
  return dump.state === DumpState.CUT || dump.state === DumpState.DAMAGED;
}

/** isUnsettled reports a dump whose end the read has not come to, and which may yet hold more than it shows. */
export function isUnsettled(dump: Dump): boolean {
  return dump.state === DumpState.READING || dump.state === DumpState.STOPPED;
}

function isRead(dump: Dump): boolean {
  return (
    dump.state === DumpState.READING || dump.tables.some((t) => standingOf(dump, t) === "reading")
  );
}

const READING_MS = 1000;

/** dumpQuery is a connection's dump as far as it is read: asked for again while it is, and when the window is back. */
export function dumpQuery(connectionId: string) {
  return queryOptions({
    queryKey: ["dump", connectionId],
    queryFn: async () => (await client.getDump({ connectionId })).dump ?? null,
    staleTime: 0,
    refetchOnWindowFocus: "always",
    refetchInterval: (query) => {
      const dump = query.state.data;
      return dump && dump.changed === "" && (isRead(dump) || dump.backup?.judging)
        ? READING_MS
        : false;
    },
  });
}

/** useDump is a connection's dump, or undefined where the connection is none or it is not known yet. */
export function useDump(connection: Connection | undefined): Dump | undefined {
  const on = connection !== undefined && isDump(connection);
  const { data } = useQuery({ ...dumpQuery(connection?.id ?? ""), enabled: on });
  return on ? (data ?? undefined) : undefined;
}

const servers: Record<string, Engine> = {
  PostgreSQL: Engine.POSTGRESQL,
  MySQL: Engine.MYSQL,
  MariaSQL: Engine.MARIADB,
  MSSQL: Engine.SQLSERVER,
};

/**
 * useRowsEngine is the engine whose SQL a connection's rows are copied in: a dump's and a backup's are of the server
 * that they came from.
 */
export function useRowsEngine(connection: Connection): Engine {
  return servers[useDump(connection)?.dialect ?? ""] ?? connection.engine;
}

export function tableOf(dump: Dump, schema: string, name: string): DumpTable | undefined {
  return dump.tables.find((t) => t.schema === schema && t.name === name);
}

/** nameOf is a dump's file name, which is what the interface calls it by. */
export function nameOf(dump: Dump): string {
  return fileName(dump.path);
}

/** toolOf is the program that made a dump, by the name it gives itself. */
export function toolOf(dump: Dump): string {
  return dump.madeBy.split(" ")[0] || "its tool";
}

/** percentOf is how much of a dump is read, never all of it before it is. */
export function percentOf(dump: Dump): number {
  if (!isUnsettled(dump)) {
    return 100;
  }
  return dump.size === 0n
    ? 0
    : Math.min(99, Math.floor(Number((dump.readBytes * 100n) / dump.size)));
}

/** brokeAt is how far into a file that can't be read to its end the read came, in percent. */
export function brokeAt(dump: Dump): number {
  return dump.size === 0n ? 0 : Number((dump.readBytes * 100n) / dump.size);
}

export function readOf(dump: Dump): string {
  return `${formatBytes(dump.readBytes)} of ${formatBytes(dump.size)}`;
}

/** bareName is a table's own name out of schema.name. */
export function bareName(qualified: string): string {
  return qualified.slice(qualified.lastIndexOf(".") + 1);
}

/** unfinished is why what needs a whole dump is off, or empty where the dump's end is known. */
export function unfinished(dump: Dump | undefined): string {
  switch (dump?.state) {
    case DumpState.READING:
      return `The dump is still being read (${percentOf(dump)}%). Its end says whether it is whole.`;
    case DumpState.STOPPED:
      return `Reading was stopped at ${percentOf(dump)}%. Read the rest of the dump first: its end says whether it is whole.`;
  }
  return judging(dump);
}

/** lostTables are the tables whose rows would come after the place a dump breaks off at. */
export function lostTables(dump: Dump): DumpTable[] {
  return dump.tables.filter((t) => t.state === DumpTableState.MISSING);
}

/** cutTable is the table a dump breaks off in, by its name, or empty where it breaks off between two. */
export function cutTable(dump: Dump): string {
  return dump.tables.find((t) => t.state === DumpTableState.CUT)?.name ?? bareName(dump.reading);
}

/** cutByFile reports a dump of a file for each table, some of which are cut short or not there: their errors say so. */
export function cutByFile(dump: Dump): boolean {
  return (
    dump.state === DumpState.CUT &&
    dump.tables.some((t) => t.error !== "" && partialWhy(dump, t) !== "")
  );
}

/** missingWords say what of a dump that breaks off is not in it: "orders is missing rows and 7 tables have none". */
export function missingWords(dump: Dump): string {
  const lost = lostTables(dump).length;
  if (cutByFile(dump)) {
    const cuts = dump.tables.filter((t) => t.state === DumpTableState.CUT);
    return `${listOf([
      ...(cuts.length === 0
        ? []
        : [
            cuts.length === 1
              ? `${cuts[0]!.name} is missing rows`
              : `${countOf(cuts.length, "table")} are missing rows`,
          ]),
      ...(lost === 0 ? [] : [`${countOf(lost, "table has", "tables have")} no rows`]),
    ])}.`;
  }
  const cut = cutTable(dump);
  const parts = [
    ...(cut === "" ? [] : [`${cut} is missing rows`]),
    ...(lost === 0
      ? []
      : [
          `${countOf(lost, "table")}${cut === "" ? "" : " after it"} ${lost === 1 ? "has" : "have"} none`,
        ]),
  ];
  return parts.length === 0
    ? "What came after that is not in the file."
    : `${listOf(parts)}.`.replace(/^./, (c) => (cut === "" ? c.toUpperCase() : c));
}

/** barren says why a table of a dump has no row to show, or nothing where it has some or may yet. */
export function barren(dump: Dump, table: DumpTable): string {
  switch (standingOf(dump, table)) {
    case "missing":
      return dump.state === DumpState.DAMAGED
        ? `The dump can't be read as far as ${table.name}'s rows.`
        : table.error !== ""
          ? `${table.name} has no rows here: ${table.error}.`
          : `The dump is cut short before ${table.name}'s rows.`;
    case "refused":
      return sentence(table.error);
    case "no-rows":
      return dump.structureOnly
        ? "This dump holds structure and no table's rows."
        : `The dump was made without ${table.name}'s rows.`;
    case "unreached":
      return dump.state === DumpState.STOPPED
        ? `Reading was stopped at ${percentOf(dump)}%, before ${table.name}'s rows.`
        : "";
  }
  return "";
}

/**
 * partialWhy is why nothing but its first rows is answered of a table the dump breaks off in or before, or whose read
 * was stopped, or empty where all of it is there or will be.
 */
export function partialWhy(dump: Dump, table: DumpTable): string {
  const standing = standingOf(dump, table);
  if (standing === "refused") {
    return barren(dump, table);
  }
  if (standing === "cut" || standing === "missing") {
    return `The ${wordOf(dump)} is cut short, and ${table.name} is not all in it.`;
  }
  return standing === "stopped" || (standing === "unreached" && dump.state === DumpState.STOPPED)
    ? `Reading was stopped, and ${table.name} is not all read. Read the rest first.`
    : "";
}

/** isAwaited reports a table whose rows are not all read, and will be. */
export function isAwaited(dump: Dump, table: DumpTable): boolean {
  const standing = standingOf(dump, table);
  return standing === "reading" || (standing === "unreached" && dump.state === DumpState.READING);
}

const quotedName = /"(?:[^"]|"")*"|`(?:[^`]|``)*`|\[[^\]]*\]|[\p{L}_][\p{L}\p{N}_$]*/gu;
const skipped = /'(?:[^']|'')*'|--[^\n]*|\/\*[\s\S]*?\*\//g;

/** namedIn are the names a statement writes, its strings and comments left out, in lower case as SQLite reads them. */
function namedIn(sql: string): Set<string> {
  const names = sql.replace(skipped, " ").match(quotedName) ?? [];
  return new Set(
    names.map((n) =>
      (/^["`[]/.test(n) ? n.slice(1, -1).replace(/""|``/g, (q) => q[0]!) : n).toLowerCase(),
    ),
  );
}

/** awaitedBy are the tables a statement names that the read has not come to the end of. */
export function awaitedBy(dump: Dump, sql: string): string[] {
  const names = namedIn(sql);
  return dump.tables
    .filter((t) => isAwaited(dump, t) && names.has(t.name.toLowerCase()))
    .map((t) => t.name);
}

/** waitingFor says which tables something waits for, and how far the read is. */
export function waitingFor(dump: Dump, names: string[]): string {
  return `Waiting for ${listOf(names)} to be read whole… ${percentOf(dump)}% of the file`;
}

/** foundSoFar is a count that more may be added to while a dump is read. */
export function foundSoFar(dump: Dump, count: number | bigint): string {
  return `${formatCount(count)}${isUnsettled(dump) ? "+" : ""}`;
}

/** countOfItems is how many items a dump has of some of its kinds. */
export function countOfItems(counts: Dump["passedOver"]): bigint {
  return counts.reduce((sum, c) => sum + c.count, 0n);
}

/** sqliteLacks names what SQLite's refusal of a statement says it has none of: "now()", or empty where it says none. */
export function sqliteLacks(message: string): string {
  const fn = /no such function: ([\w.]+)/i.exec(message);
  if (fn) {
    return `${fn[1]}()`;
  }
  return /unrecognized token: ":"/.test(message) ? "::type casts" : "";
}
