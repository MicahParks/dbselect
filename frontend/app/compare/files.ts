import type { FileKind } from "~/lib/desktop";
import type { Comparison, SourceFormat } from "~/workspace/store";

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
  /** target is a kind Apply could write to; the others are only ever the source. */
  target: boolean;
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
export function sourceFile(c: Comparison): SourceFile | undefined {
  return c.file === undefined
    ? undefined
    : {
        kind: sourceKind(c.file.format),
        path: c.file.path,
        name: fileName(c.file.path),
        schema: c.file.schema,
      };
}
