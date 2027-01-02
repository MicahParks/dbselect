import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faFilterSlash } from "@fortawesome/sharp-solid-svg-icons/faFilterSlash";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";

import { EmptyState } from "~/components/feedback";
import { wordOf } from "~/files/kinds";
import { fileName } from "~/files/model";
import { DumpTableState } from "~/gen/dbselect/v1/dump_pb";
import { JsonRows, type OpenFile } from "~/gen/dbselect/v1/files_pb";
import { useWorkspace } from "~/workspace/context";
import type { RowsActions } from "./rows-tools";

/** Narrowed is what the rows are read under, where that is not all of them. */
interface Narrowed {
  /** prefix is the condition box's word, and condition what is in it, or "". */
  prefix: string;
  condition: string;
  /** search is the text searched for, or "". */
  search: string;
  /** columns is a filter on a column. */
  columns: boolean;
}

/** noRows says what a file without a row holds. */
function noRows(file: OpenFile): string {
  const name = fileName(file.file?.path ?? "");
  if (file.sheet) {
    return file.sheet.headerRow === 0
      ? `${file.sheet.name} of ${name} holds no cell.`
      : `${file.sheet.name} of ${name} has a header row and nothing under it.`;
  }
  if (file.file?.json) {
    return file.file.json.rows === JsonRows.ARRAY
      ? `${name} is an empty array.`
      : `${name} holds no element.`;
  }
  if (file.file?.dbf) {
    return `${name} holds no record${file.dbfFacts?.deletedRows ? " that is not deleted" : ""}.`;
  }
  return `${name} ${file.file?.csv?.header ? "has a header row and nothing under it." : "holds nothing but empty lines."}`;
}

/**
 * RowsEmpty fills the grid of a table that shows no row: what narrows the rows to none, else what the table is, with
 * what would put a row there.
 */
export function RowsEmpty({
  name,
  isTable,
  narrowed,
  file,
  dumped,
  actions,
}: {
  name: string;
  /** isTable is false for a view. */
  isTable: boolean;
  narrowed?: Narrowed;
  file?: OpenFile;
  /** dumped is a table of a dump, by how it stands there, and why its rows cannot be read, or "". */
  dumped?: { state: DumpTableState; none: string };
  actions: RowsActions;
}) {
  const { connection } = useWorkspace();
  if (narrowed) {
    const { prefix, condition, search, columns } = narrowed;
    const under = columns ? " under the columns' filters." : ".";
    return (
      <EmptyState
        icon={faFilterSlash}
        title="No rows match"
        actions={
          <wa-button size="s" appearance="outlined" onClick={actions.clear}>
            Clear filters
          </wa-button>
        }
      >
        {condition !== "" ? (
          <>
            Nothing meets{" "}
            <span className="mono rows-condition">
              {prefix} {condition}
            </span>
            {under}
          </>
        ) : search === "" ? (
          "Nothing meets the columns' filters."
        ) : (
          `No column holds “${search}”${under}`
        )}
      </EmptyState>
    );
  }
  if (dumped) {
    const title =
      dumped.none === ""
        ? "No rows"
        : dumped.state === DumpTableState.REFUSED
          ? "This table is not read"
          : "No rows in the file";
    return (
      <EmptyState icon={faTable} title={title}>
        {dumped.none || `The ${wordOf(connection)} holds ${name} with nothing in it.`}
      </EmptyState>
    );
  }
  if (file) {
    return (
      <EmptyState
        icon={faTable}
        title={file.sheet?.headerRow === 0 ? "This sheet is empty" : "No rows"}
      >
        {noRows(file)}
      </EmptyState>
    );
  }
  const { insert, fill } = actions;
  const inserts = insert.why === "";
  const imports = actions.import.why === "";
  return (
    <EmptyState
      icon={faTable}
      title={isTable ? "This table is empty" : "No rows here"}
      actions={
        inserts || imports ? (
          <>
            {inserts && (
              <wa-button size="s" appearance="outlined" onClick={insert.run}>
                Insert a row
              </wa-button>
            )}
            {imports && (
              <wa-button size="s" appearance="plain" onClick={actions.import.run}>
                Import a file…
              </wa-button>
            )}
            {fill?.why === "" && (
              <wa-button size="s" appearance="plain" onClick={fill.run}>
                Generate test data…
              </wa-button>
            )}
          </>
        ) : undefined
      }
    >
      {inserts
        ? "A row you insert is staged here until you commit it."
        : isTable
          ? insert.why
          : "Its query returns nothing now."}
    </EmptyState>
  );
}
