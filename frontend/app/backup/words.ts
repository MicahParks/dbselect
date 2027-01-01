import { isDump } from "~/files/model";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import type { Dump, DumpTable } from "~/gen/dbselect/v1/dump_pb";
import { countOf, listOf } from "~/lib/text";

/** BACKUP_MARK is a SQL Server backup's two letters, where a connection's are its engine's. */
const BACKUP_MARK = "BA";

/** isBackup reports a connection that is a SQL Server backup, whose tables are read out of its pages. */
export function isBackup(connection: Connection): boolean {
  return isDump(connection) && connection.files?.files[0]?.backup !== undefined;
}

export function fileMark(connection: Connection, dump: string): string {
  return isBackup(connection) ? BACKUP_MARK : dump;
}

/** doubtful are a backup's tables that were written to while it was taken, or may have been. */
export function doubtful(dump: Dump): DumpTable[] {
  return dump.tables.filter((t) => t.doubt !== "");
}

/** judging is why what takes a table's rows for good waits, or empty once the backup's log is read. */
export function judging(dump: Dump | undefined): string {
  return dump?.backup?.judging
    ? "The backup's log is still being read. It says which tables were written to while the backup was taken."
    : "";
}

const NAMED = 3;

/** doubtWords say which of a backup's tables may not hold the rows a restore would give. */
export function doubtWords(tables: DumpTable[]): string {
  const names = tables.slice(0, NAMED).map((t) => `${t.schema}.${t.name}`);
  if (tables.length > NAMED) {
    names.push(countOf(tables.length - NAMED, "more table", "more tables"));
  }
  return `${listOf(names)} ${tables.length === 1 ? "was" : "were"} written to while the backup was taken, or may have been. A restore could give other rows.`;
}

/** sentence is a reason as one of its own: "It is a columnstore table." */
export function sentence(reason: string): string {
  const text = reason.replace(/^./, (c) => c.toUpperCase());
  return /[.!?]$/.test(text) ? text : `${text}.`;
}
