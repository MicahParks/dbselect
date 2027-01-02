import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCodeCompare } from "@fortawesome/sharp-solid-svg-icons/faCodeCompare";
import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
import { faDiagramProject } from "@fortawesome/sharp-solid-svg-icons/faDiagramProject";
import { faFileArrowDown } from "@fortawesome/sharp-solid-svg-icons/faFileArrowDown";
import { faFileCsv } from "@fortawesome/sharp-solid-svg-icons/faFileCsv";
import { faFileLines } from "@fortawesome/sharp-solid-svg-icons/faFileLines";
import { faFlaskVial } from "@fortawesome/sharp-solid-svg-icons/faFlaskVial";
import { faMinus } from "@fortawesome/sharp-solid-svg-icons/faMinus";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faRightLongToLine } from "@fortawesome/sharp-solid-svg-icons/faRightLongToLine";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";

import type { Command } from "~/components/palette";
import { addsFrom } from "~/files/add-table-dialog";
import { isWholeFile, wordOf } from "~/files/kinds";
import { fileIcon, type FileKind, kindOf } from "~/files/model";
import { type RelationDetails, RelationKind } from "~/gen/dbselect/v1/catalog_pb";
import { Capability, type Connection } from "~/gen/dbselect/v1/connection_pb";
import type { OpenFile } from "~/gen/dbselect/v1/files_pb";
import { can, engineText, speaksSql } from "~/lib/engine";
import { qualify } from "~/lib/syntax";
import { isStoredTable } from "./kinds";

/** TableAction is one thing to do with a table, as its menu and the command palette both offer it. */
interface TableAction {
  id: string;
  icon: IconDefinition;
  label: string;
  /** hint follows the name in the menu: what the action does, or why it is off. */
  hint: string;
  /** off is one that cannot be done now: the menu disables it, and the palette leaves it out. */
  off?: boolean;
  /** palette is what the command palette says of it where the menu says otherwise. It has none of one without. */
  palette?: { label?: string; detail?: string; keywords?: string };
  run: () => void;
}

/** COPY is the id of the action whose hint is the table's own name, which the menu sets apart from the rest. */
export const COPY = "copy-name";

/** TableRuns are what the actions do, by their ids. One that the table has no use for is left out. */
interface TableRuns {
  query: (sql: string) => void;
  diagram: () => void;
  document: () => void;
  dump: () => void;
  fill: () => void;
  compare: () => void;
  compareFile: () => void;
  readAs: () => void;
  addTable: () => void;
  removeTable?: () => void;
  reopen: () => void;
  close: () => void;
  convert?: () => void;
  copy: (name: string) => void;
}

const readAsWords: Record<FileKind, string> = {
  csv: "another delimiter, encoding, or header",
  json: "another array, or nested values as columns",
  sheet: "another range or header",
  dbf: "another encoding, or its deleted rows",
};

/** tableActions are all there is to do with a table, in the order the menu and the palette have them. */
export function tableActions({
  connection,
  relation,
  file,
  dumps,
  unread,
  runs,
}: {
  connection: Connection;
  relation: RelationDetails;
  /** file is the data file the table is read from, where it is. */
  file: OpenFile | undefined;
  /** dumps is a database whose own tool dumps one table. */
  dumps: boolean;
  /** unread says that the table's dump is still read, which what takes all of it waits for. */
  unread: string;
  runs: TableRuns;
}): TableAction[] {
  const { schema, name, kind } = relation;
  const has = (capability: Capability) => can(connection, capability);
  const stored = isStoredTable(kind);
  const wholeFile = isWholeFile(connection);
  const compares = stored && has(Capability.DATA_COMPARE);
  const qualified = qualify(connection.engine, schema, name);
  // A MongoDB command names a collection alone, and no Redis command names the table its keys are shown as.
  const words = engineText(connection.engine);
  const copied = words.keyPattern ? "" : words.extendedJSON ? name : qualified;
  const dumpWhy = connection.savedName === "" ? "save the connection to dump it" : "";
  const adds = file ? addsFrom(file) : "";
  const { removeTable, convert } = runs;

  const offered: (TableAction | false | undefined)[] = [
    speaksSql(connection.engine) && {
      id: "query",
      icon: faTerminal,
      label: "Query this table",
      hint: "a SELECT in a new tab",
      palette: { keywords: "select sql new query tab" },
      run: () => runs.query(`SELECT * FROM ${qualified}`),
    },
    has(Capability.ER_DIAGRAM) &&
      kind !== RelationKind.VIEW && {
        id: "diagram",
        icon: faDiagramProject,
        label: "ER diagram",
        hint: "centered on this table",
        palette: {
          label: "ER diagram of this table",
          keywords: "entity relationship foreign keys",
        },
        run: runs.diagram,
      },
    has(Capability.SCHEMA_DOCUMENT) && {
      id: "document",
      icon: faFileLines,
      label: "Document this table…",
      hint: "as HTML or Markdown",
      palette: { keywords: "documentation data dictionary html markdown export" },
      run: runs.document,
    },
    has(Capability.DUMP_RESTORE) &&
      dumps && {
        id: "dump",
        icon: faFileArrowDown,
        label: "Dump…",
        hint: dumpWhy || "with the database's own tool",
        off: dumpWhy !== "",
        palette: { keywords: "backup export pg_dump mysqldump file" },
        run: runs.dump,
      },
    stored &&
      has(Capability.TEST_DATA) && {
        id: "test-data",
        icon: faFlaskVial,
        label: "Generate test data…",
        hint: connection.readOnly ? "this session is read-only" : "made-up rows, added to it",
        off: connection.readOnly,
        run: runs.fill,
      },
    compares && {
      id: "compare-data",
      icon: faCodeCompare,
      label: wholeFile ? "Compare with a table…" : file ? "Compare…" : "Compare data…",
      hint:
        unread ||
        (wholeFile
          ? `to find what it has and the ${wordOf(connection)} does not`
          : file
            ? "with another file or a table"
            : "with another schema's"),
      off: unread !== "",
      palette: {
        label: "Compare data…",
        keywords: "diff difference rows sync another schema staging production",
      },
      run: runs.compare,
    },
    compares &&
      !file && {
        id: "compare-file",
        icon: faFileCsv,
        label: "Compare with a file…",
        hint: "CSV, Excel, JSON, a dump, or a backup",
        off: unread !== "",
        palette: { keywords: "diff difference rows sync csv tsv excel xlsx json dbf" },
        run: runs.compareFile,
      },
    file && {
      id: "read-as",
      icon: fileIcon(file.file?.path ?? ""),
      label: "Read as…",
      hint: readAsWords[kindOf(file)],
      palette: { keywords: "delimiter encoding header quote csv range sheet array nested deleted" },
      run: runs.readAs,
    },
    file &&
      adds !== "" && {
        id: "add-table",
        icon: faPlus,
        label: "Add a table…",
        hint: `of ${adds}`,
        palette: {
          label: "Add a table from this file…",
          detail: `of ${adds}`,
          keywords: "named range cells array json sheet",
        },
        run: runs.addTable,
      },
    file &&
      removeTable && {
        id: "remove-table",
        icon: faMinus,
        label: "Remove this table",
        hint: "the file is not touched",
        run: removeTable,
      },
    file && {
      id: "reopen",
      icon: faArrowsRotate,
      label: "Open it again",
      hint: "as it is on disk now",
      run: runs.reopen,
    },
    file && {
      id: "close-file",
      icon: faXmark,
      label: "Close file",
      hint:
        (file.sheetFacts?.sheets ?? 1) > 1
          ? "every sheet of it; the file is not touched"
          : "closes it here; the file is not touched",
      palette: {},
      run: runs.close,
    },
    convert && {
      id: "convert",
      icon: faRightLongToLine,
      label: "Convert to another database…",
      hint: "this table, or its schema",
      run: convert,
    },
    copied !== "" && {
      id: COPY,
      icon: faCopy,
      label: "Copy name",
      hint: copied,
      palette: { detail: copied },
      run: () => runs.copy(copied),
    },
  ];
  return offered.filter((action) => action !== false && action !== undefined);
}

/** commandsOf are the palette's: what can be done now. on names the table. */
export function commandsOf(actions: TableAction[], on: string): Command[] {
  return actions.flatMap(({ id, icon, label, off, palette, run }) =>
    palette && !off
      ? [{ id: `table:${id}`, group: "This table", label, detail: on, icon, run, ...palette }]
      : [],
  );
}
