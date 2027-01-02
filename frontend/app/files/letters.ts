import { type Connection, Engine, type SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import type { DataFile } from "~/gen/dbselect/v1/files_pb";
import { engineMark } from "~/lib/engine";

/** DUMP_LETTERS are a database dump's two letters, where a connection's are its engine's. */
export const DUMP_LETTERS = "DU";
const BACKUP = "BA";
const CSV = "CS";

/** byName are the letters of a file whose name ends so. */
const byName: Record<string, string> = {
  ".xlsx": "XL",
  ".xlsm": "XL",
  ".xlsb": "XL",
  ".xls": "XL",
  ".xltx": "XL",
  ".xlt": "XL",
  ".ods": "OD",
  ".ots": "OD",
  ".fods": "OD",
  ".json": "JS",
  ".jsonl": "JS",
  ".ndjson": "JS",
  ".geojson": "JS",
  ".dbf": "DF",
  ".csv": CSV,
  ".tsv": CSV,
  ".tab": CSV,
  ".txt": CSV,
  ".bak": BACKUP,
};

/** named are a file's letters by its name, before what packed it. */
function named(path: string): string | undefined {
  const name = path.toLowerCase().replace(/\.(gz|zst|bz2|xz|lz4)$/, "");
  return byName[/\.[^./\\]*$/.exec(name)?.[0] ?? ""];
}

/** fileLetters are one file's: by what it is read as where that is said, and by its name else. */
function fileLetters(file: DataFile, open: boolean): string {
  const by = named(file.path);
  if (file.backup !== undefined) {
    return BACKUP;
  }
  if (file.dump) {
    return DUMP_LETTERS;
  }
  if (file.workbook) {
    return by === "OD" ? by : "XL";
  }
  if (file.json) {
    return "JS";
  }
  if (file.dbf) {
    return "DF";
  }
  // Only the server says that a file is a dump: a saved one of no data file's name is taken for one.
  return file.csv || open ? (by === undefined || by === BACKUP ? CSV : by) : (by ?? DUMP_LETTERS);
}

/**
 * lettersOf are the two letters drawn in a block where a connection is named: its engine's, and for files the kind of
 * file they are, which an engine's letters would say of none. Files of several kinds keep the engine's.
 */
function lettersOf(engine: Engine, files: readonly DataFile[], open: boolean): string {
  if (engine !== Engine.FILES) {
    return engineMark(engine);
  }
  const kinds = new Set(files.map((f) => fileLetters(f, open)));
  return kinds.size === 1 ? [...kinds][0]! : engineMark(engine);
}

/** openLetters are an open connection's. */
export function openLetters(c: Connection): string {
  return lettersOf(c.engine, c.files?.files ?? [], true);
}

/** savedLetters are a saved connection's. */
export function savedLetters(c: SavedConnection): string {
  const target = c.source.case === "fields" ? c.source.value.target : undefined;
  return lettersOf(c.engine, target?.case === "files" ? target.value.files : [], false);
}
