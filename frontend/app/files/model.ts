import { toJsonString } from "@bufbuild/protobuf";
import { faBracketsCurly } from "@fortawesome/sharp-solid-svg-icons/faBracketsCurly";
import { faDatabase } from "@fortawesome/sharp-solid-svg-icons/faDatabase";
import { faFileCsv } from "@fortawesome/sharp-solid-svg-icons/faFileCsv";
import { faFileExcel } from "@fortawesome/sharp-solid-svg-icons/faFileExcel";
import { queryOptions, useQuery } from "@tanstack/react-query";

import { type Connection, Engine } from "~/gen/dbselect/v1/connection_pb";
import {
  type ColumnSummary,
  type CsvLayout,
  DataFileSchema,
  DbfDeleted,
  type DbfLayout,
  JsonRows,
  type JsonLayout,
  type OpenFile,
  type SheetLayout,
} from "~/gen/dbselect/v1/files_pb";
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

/** DOS_ENCODINGS are those a dBASE file may be in: the DOS pages, then Windows', then the rest. */
export const DOS_ENCODINGS: { value: string; name: string }[] = [
  { value: "cp437", name: "CP437, US" },
  { value: "cp850", name: "CP850, Western Europe" },
  { value: "cp852", name: "CP852, Central Europe" },
  { value: "cp860", name: "CP860, Portuguese" },
  { value: "cp863", name: "CP863, French Canadian" },
  { value: "cp865", name: "CP865, Nordic" },
  { value: "cp866", name: "CP866, Russian" },
  ...Array.from({ length: 9 }, (_, i) => ({
    value: `windows-125${i}`,
    name: `Windows-125${i}`,
  })),
  { value: "windows-874", name: "Windows-874" },
  { value: "macintosh", name: "Mac Roman" },
  { value: "x-mac-cyrillic", name: "Mac Cyrillic" },
  ...ENCODINGS.filter((e) => !/^(windows|utf-16)/.test(e.value)),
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

/** FileKind is what a file is read as. */
export type FileKind = "csv" | "json" | "sheet" | "dbf";

export function kindOf(file: OpenFile): FileKind {
  if (file.sheet) {
    return "sheet";
  }
  return file.detectedJson ? "json" : file.file?.dbf ? "dbf" : "csv";
}

/** fileIcon is a file's by its name, which is all that a catalog knows of it. */
export function fileIcon(path: string) {
  const ext = /\.[^.]*$/.exec(path.toLowerCase())?.[0] ?? "";
  if (ext.startsWith(".xl") || ext === ".ods" || ext === ".ots") {
    return faFileExcel;
  }
  if (ext === ".dbf") {
    return faDatabase;
  }
  return [".json", ".jsonl", ".ndjson", ".geojson"].includes(ext) ? faBracketsCurly : faFileCsv;
}

/** jsonOf is how a JSON file's table is read, one added to the file as well as its own. */
export function jsonOf({ file, added }: Pick<OpenFile, "file" | "added">): JsonLayout | undefined {
  const layout = added === "" ? undefined : file?.added[0]?.layout;
  return layout?.case === "json" ? layout.value : file?.json;
}

/** readWords are how a table's file is read, a word or two for each part, the ones that tell most first. */
export function readWords(file: OpenFile): string[] {
  const { csv, dbf } = file.file ?? {};
  const json = jsonOf(file);
  if (file.sheet) {
    return sheetWords(file, file.sheet);
  }
  if (json) {
    return jsonWords(json);
  }
  if (dbf) {
    return dbfWords(file, dbf);
  }
  return csv ? layoutWords(csv) : [];
}

function jsonWords(layout: JsonLayout): string[] {
  const rows: Record<JsonRows, string> = {
    [JsonRows.UNSPECIFIED]: "JSON",
    [JsonRows.ARRAY]: "JSON array",
    [JsonRows.LINES]: "JSON lines",
    [JsonRows.VALUES]: "JSON values",
    [JsonRows.INSIDE]: `rows from ${layout.path}`,
    [JsonRows.OBJECT]: "one object",
  };
  return [
    rows[layout.rows],
    layout.levels === 0 ? "nested values stay JSON" : "nested objects are columns",
  ];
}

function sheetWords(file: OpenFile, layout: SheetLayout): string[] {
  const facts = file.sheetFacts;
  const last = layout.headerRow + layout.headerRows - 1;
  return [
    facts && facts.sheets > 1
      ? `${layout.name}, sheet ${facts.position} of ${facts.sheets}`
      : layout.name,
    ...(facts?.range ? [facts.range] : []),
    layout.headerRow === 0
      ? "no header row"
      : last > layout.headerRow
        ? `header rows ${layout.headerRow}–${last}`
        : `header row ${layout.headerRow}`,
    ...(layout.fillMerged ? ["merged cells repeated"] : []),
    ...(layout.shown ? ["as the sheet shows them"] : []),
    ...(facts?.dates1904 ? ["1904 dates"] : []),
    ...(facts?.macros ? ["macros not run"] : []),
    ...(facts?.hidden ? ["hidden sheet"] : []),
  ];
}

function dbfWords(file: OpenFile, layout: DbfLayout): string[] {
  const facts = file.dbfFacts;
  return [
    facts?.version || "dBASE",
    ...(facts?.encodingFrom
      ? [`${nameOf(DOS_ENCODINGS, layout.encoding)}, from ${facts.encodingFrom}`]
      : file.detectedDbf?.encoding !== layout.encoding
        ? [nameOf(DOS_ENCODINGS, layout.encoding)]
        : []),
    ...(facts?.shapefile ? ["shapefile attributes"] : []),
  ];
}

/** Unsure is a guess worth a look: the words that always show, and the rest where there is room. */
export interface Unsure {
  text: string;
  rest?: string;
}

/** unsureOf are what was guessed of how a file is read, or what its name says that it is not. */
export function unsureOf(file: OpenFile): Unsure[] {
  const { csv, json, dbf } = file.file ?? {};
  const out: Unsure[] = [];
  if (file.namedOtherwise !== "") {
    out.push({ text: `named ${file.namedOtherwise}` });
  }
  if (json?.rows === JsonRows.INSIDE && file.arrays.length > 1) {
    out.push({ text: `1 of ${file.arrays.length} arrays` });
  }
  if (csv && !/^utf-/.test(csv.encoding) && file.detected?.encoding === csv.encoding) {
    out.push({ text: "encoding guessed" });
  }
  if (dbf && !file.dbfFacts?.encodingFrom && file.detectedDbf?.encoding === dbf.encoding) {
    const rest = `, read as ${nameOf(DOS_ENCODINGS, dbf.encoding)}`;
    out.push({ text: "encoding not stated", rest });
  }
  return out;
}

/** deletedText says how many rows a dBASE file marks deleted, empty where none is. */
export function deletedText(file: OpenFile): string {
  const deleted = file.dbfFacts?.deletedRows ?? 0n;
  const shown = file.file?.dbf?.deleted === DbfDeleted.LEAVE_OUT ? "left out" : "shown";
  return deleted === 0n
    ? ""
    : `${formatCount(deleted)} deleted ${deleted === 1n ? "row" : "rows"} ${shown}`;
}

/** malformed is how many of a file's rows are not as its others are, or how many things in it are worth a look. */
export function malformed(file: OpenFile): bigint {
  return file.issues.reduce(
    (sum, issue) => sum + issue.count,
    file.shortRows + file.longRows + file.unreadableRows,
  );
}

/** malformedText says what malformed counts. */
export function malformedText(file: OpenFile): string {
  const one = malformed(file) === 1n;
  if (kindOf(file) === "csv") {
    return `${one ? "row" : "rows"} malformed`;
  }
  const whole = file.issues.every((issue) => issue.id === "cut");
  const what = whole ? "problem" : kindOf(file) === "json" ? "row" : "cell";
  return `${what}${one ? "" : "s"} to check`;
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

/** rangeProblem says why a text is not a sheet's range or one of its names, empty where it is. */
export function rangeProblem(text: string, names: { name: string }[]): string {
  const range = text.trim();
  if (range === "" || names.some((n) => n.name.toLowerCase() === range.toLowerCase())) {
    return "";
  }
  const cells = range.replaceAll("$", "");
  const whole =
    /^([a-z]{1,3}[1-9]\d{0,6})(:[a-z]{1,3}[1-9]\d{0,6})?$|^[a-z]{1,3}:[a-z]{1,3}$|^[1-9]\d{0,6}:[1-9]\d{0,6}$/i;
  return whole.test(cells) ? "" : `${range} is not a range.`;
}

/** readAt tells one reading of a file from another: by when it changed last, and by how it is read. */
export function readAt({ modifyTime, size, file }: OpenFile): string {
  const layout = file ? toJsonString(DataFileSchema, file) : "";
  return [modifyTime?.seconds, modifyTime?.nanos, size, layout].join(" ");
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
