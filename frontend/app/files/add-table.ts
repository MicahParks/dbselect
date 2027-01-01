import { create } from "@bufbuild/protobuf";

import {
  type AddedTable,
  AddedTableSchema,
  type DataFile,
  DataFileSchema,
} from "~/gen/dbselect/v1/files_pb";
import { fileName } from "./model";

/** layoutOf is how a table is read, out of a file that holds that alone. */
function layoutOf(file: DataFile): AddedTable["layout"] {
  const [sheet] = file.workbook?.sheets ?? [];
  if (sheet) {
    return { case: "sheet", value: sheet };
  }
  return file.json ? { case: "json", value: file.json } : { case: undefined };
}

/** withAdded is a file with a table read out of it beside its own, in place of the one of that name. */
export function withAdded(before: DataFile, name: string, as: DataFile): DataFile {
  const table = create(AddedTableSchema, { name, layout: layoutOf(as) });
  const at = before.added.findIndex((a) => a.name === name);
  return create(DataFileSchema, {
    ...before,
    added: at < 0 ? [...before.added, table] : before.added.with(at, table),
  });
}

/** withoutAdded is a file without a table that was added to it. */
export function withoutAdded(before: DataFile, name: string): DataFile {
  return create(DataFileSchema, { ...before, added: before.added.filter((a) => a.name !== name) });
}

/** nameFor is a table's name by the range or the array it is read from. */
export function nameFor(from: string): string {
  return from
    .replaceAll("$", "")
    .replace(/[^\p{L}\p{N}]+/gu, "_")
    .replace(/^_+|_+$/g, "");
}

/** addedNameProblem says why a table can't be added by a name, empty where it can. */
export function addedNameProblem(file: DataFile | undefined, name: string): string {
  const wanted = name.trim().toLowerCase();
  if (wanted === "") {
    return "A table needs a name.";
  }
  return file?.added.some((a) => a.name.toLowerCase() === wanted)
    ? `A table ${name.trim()} is already read from ${fileName(file.path)}.`
    : "";
}
