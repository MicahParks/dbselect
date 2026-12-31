import { queryOptions, useQuery } from "@tanstack/react-query";

import { type Connection, Engine } from "~/gen/dbselect/v1/connection_pb";
import type { ColumnSummary, CsvLayout, OpenFile } from "~/gen/dbselect/v1/files_pb";
import { client } from "~/lib/api";
import { countOf, formatCount } from "~/lib/text";

/** isFiles reports a connection whose tables are the customer's own data files. */
export function isFiles(connection: Connection): boolean {
  return connection.engine === Engine.FILES;
}

/** fileName is a path's last part, on whichever system wrote it. */
export function fileName(path: string): string {
  return path.split(/[\\/]/).pop() || path;
}

export const DELIMITERS: { value: string; name: string }[] = [
  { value: ",", name: "Comma" },
  { value: "\t", name: "Tab" },
  { value: ";", name: "Semicolon" },
  { value: "|", name: "Pipe" },
];

export const ENCODINGS: { value: string; name: string }[] = [
  { value: "utf-8", name: "UTF-8" },
  { value: "utf-16le", name: "UTF-16 LE" },
  { value: "utf-16be", name: "UTF-16 BE" },
  { value: "iso-8859-1", name: "Latin-1" },
  { value: "windows-1250", name: "Windows-1250" },
  { value: "windows-1251", name: "Windows-1251" },
  { value: "windows-1252", name: "Windows-1252" },
  { value: "shift_jis", name: "Shift JIS" },
  { value: "euc-jp", name: "EUC-JP" },
  { value: "gb18030", name: "GBK or GB18030" },
  { value: "big5", name: "Big5" },
  { value: "euc-kr", name: "EUC-KR" },
];

export const QUOTES: { value: string; name: string }[] = [
  { value: '"', name: "Double quote" },
  { value: "'", name: "Single quote" },
  { value: "", name: "None" },
];

/** nameOf is a choice's name, or its value where it is none of them. */
export function nameOf(choices: { value: string; name: string }[], value: string): string {
  return choices.find((c) => c.value === value)?.name ?? value;
}

/** layoutWords are how a file is read, a word or two for each part. */
export function layoutWords(layout: CsvLayout): string[] {
  return [
    nameOf(DELIMITERS, layout.delimiter).toLowerCase(),
    nameOf(ENCODINGS, layout.encoding),
    layout.header ? "header row" : "no header row",
    layout.quote === "" ? "not quoted" : `quoted with ${layout.quote}`,
  ];
}

/** malformed is how many of a file's rows are not as its others are. */
export function malformed(file: OpenFile): bigint {
  return file.shortRows + file.longRows + file.unreadableRows;
}

/** fieldsText says how many fields a row has beside how many it should. */
export function fieldsText(fields: number, expected: number, header: boolean): string {
  return `${countOf(fields, "field")}, ${header ? "the header" : "the first row"} has ${expected}`;
}

/** summaryRow is a column's statistics as the listing shows them. A quoted empty field is text, and is told apart. */
export function summaryRow(name: string, s: ColumnSummary) {
  const empty = formatCount(s.nullRows);
  return {
    name,
    empty: s.emptyRows === 0n ? empty : `${empty} and ${formatCount(s.emptyRows)} quoted`,
    distinct: formatCount(s.distinct),
    least: s.least,
    greatest: s.greatest,
    sum: s.sumRounded ? `≈ ${s.sum}` : s.sum,
  };
}

/** readAt tells one reading of a file from another: by when it changed last, and by how it is read. */
export function readAt({ modifyTime, size, file }: OpenFile): string {
  const layout = file?.csv ? layoutWords(file.csv) : [];
  return [modifyTime?.seconds, modifyTime?.nanos, size, ...layout].join(" ");
}

const READING_MS = 250;

/** openFileQuery is a table's file as far as it is read: asked for again while it is, and when the window is back. */
export function openFileQuery(connectionId: string, table: string) {
  return queryOptions({
    queryKey: ["openFile", connectionId, table],
    queryFn: async () => (await client.getOpenFile({ connectionId, table })).file,
    staleTime: 0,
    refetchOnWindowFocus: "always",
    refetchInterval: (query) => {
      const file = query.state.data;
      return !file || file.done || file.error !== "" || file.changed !== "" ? false : READING_MS;
    },
  });
}

/** useOpenFile is the file a table of the connection reads, or undefined where the connection has no files. */
export function useOpenFile(connection: Connection, table: string): OpenFile | undefined {
  return useQuery({ ...openFileQuery(connection.id, table), enabled: isDataFiles(connection) })
    .data;
}

/** isDump reports a connection that is one database dump, whose tables are read out of it. */
export function isDump(connection: Connection): boolean {
  return connection.files?.files[0]?.dump ?? false;
}

/** isDataFiles reports a connection each of whose tables is a file of its own, which a dump's are not. */
export function isDataFiles(connection: Connection): boolean {
  return isFiles(connection) && !isDump(connection);
}
