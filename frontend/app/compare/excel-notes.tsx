import { timestampDate } from "@bufbuild/protobuf/wkt";
import type { ReactNode } from "react";

import type { DataExport, DataTable, DataTableResult } from "~/gen/dbselect/v1/data_compare_pb";
import { countOf, formatCount, listOf } from "~/lib/text";

interface Note {
  id: string;
  chip: string;
  tone?: "chip-quiet" | "chip-warning";
  says: ReactNode;
}

const times = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });

/** exportedAt is when a file was exported, as the machine writes a time. */
function exportedAt(of: DataExport): string {
  return of.exportTime ? times.format(timestampDate(of.exportTime)) : "an unknown time";
}

/** sourceNotes say what a workbook is known to be before its rows are compared. */
export function sourceNotes(table: DataTable): Note[] {
  const { exported: of } = table;
  if (!of && table.key.length === 0 && table.reason === "") {
    // Whole rows: nothing found is an update, and none of it can be synced.
    return table.unrecordedReason === ""
      ? []
      : [
          {
            id: "workbook",
            chip: "edits not told",
            tone: "chip-warning",
            says: `The file was exported to be edited, but ${table.unrecordedReason}.`,
          },
        ];
  }
  if (!of) {
    return table.excel
      ? [
          {
            id: "workbook",
            chip: table.unrecordedReason === "" ? "Excel" : "record not read",
            tone: table.unrecordedReason === "" ? "chip-quiet" : "chip-warning",
            says: (
              <>
                {table.unrecordedReason === ""
                  ? "The file does not say how its rows were when they were exported"
                  : `The file was exported to be edited, but ${table.unrecordedReason}`}
                . So a row that the database changed since then counts as an update, and a row that
                is not in the file as a delete.
              </>
            ),
          },
        ]
      : [];
  }
  const notes: Note[] = [
    {
      id: "exported",
      chip: "exported to edit",
      tone: "chip-quiet",
      says: (
        <>
          Exported {exportedAt(of)}
          {of.partial && ", some of the table's rows"}. Only what was edited in the file since then
          is compared.
        </>
      ),
    },
  ];
  if (of.elsewhere) {
    notes.push({
      id: "elsewhere",
      chip: "another table",
      tone: "chip-warning",
      says: (
        <>
          The file was exported from{" "}
          <span className="mono">
            {of.schema}.{of.table}
          </span>
          {of.table === table.target ? " of another database or schema" : ""}, not from this table.
        </>
      ),
    });
  }
  if (of.missingColumns.length > 0) {
    notes.push({
      id: "missing",
      chip: `${countOf(of.missingColumns.length, "column")} gone`,
      tone: "chip-warning",
      says: (
        <>
          <span className="mono">{listOf(of.missingColumns)}</span>{" "}
          {of.missingColumns.length === 1 ? "was" : "were"} exported and{" "}
          {of.missingColumns.length === 1 ? "is" : "are"} not in the file: the table keeps its
          values. Pair a renamed column under Narrow.
        </>
      ),
    });
  }
  if (of.unnumbered) {
    notes.push({
      id: "unnumbered",
      chip: "rows not numbered",
      tone: "chip-warning",
      says: (
        <>
          The hidden column <span className="mono">dbselect_row</span> is gone, so a row is known by
          its key alone.
        </>
      ),
    });
  }
  if (of.otherSheets.length > 0) {
    notes.push({
      id: "sheets",
      chip: countOf(of.otherSheets.length + 1, "sheet"),
      tone: "chip-warning",
      says: (
        <>
          <span className="mono">{listOf(of.otherSheets)}</span>{" "}
          {of.otherSheets.length === 1 ? "has" : "have"} rows of the export too, and only{" "}
          <span className="mono">{table.source}</span> is compared. To compare another, open the
          file and start from that sheet.
        </>
      ),
    });
  }
  return notes;
}

/** unprovenSays is why nothing of a workbook starts checked. */
export function unprovenSays(table: DataTable, result: DataTableResult): string {
  const { exported: of } = table;
  if (!of) {
    return table.unrecordedReason === ""
      ? "The file was not exported to be edited, so it does not say how its rows were. What the database changed since then looks like an edit, and rows added since then like deletes."
      : `The file was exported to be edited, but ${table.unrecordedReason}. What the database changed since then looks like an edit, and rows added since then like deletes.`;
  }
  if (of.otherSheets.length > 0) {
    return `More than one sheet has rows of the export, and only ${table.source} is compared.`;
  }
  if (of.unnumbered) {
    return "The hidden column that numbered the rows is gone, so each is known by its key alone. If keys were sorted or moved without the rest of their rows, an edit may belong to another row.";
  }
  const moved = result.edits?.moved ?? [];
  if (moved.length > 0) {
    return `Edited cells of ${listOf(moved.map((c) => c.column))} hold values that other rows were exported with, as when cells are sorted, moved, or pasted without the rest of their rows. The updates may belong to other rows.`;
  }
  if (result.edits?.covered) {
    return `${countOf(Number(result.edits.covered), "update")} ${result.edits.covered === 1n ? "is of a row" : "are of rows"} edited in one run with rows that the sheet hides. What is pasted over filtered rows fills the hidden ones too, so values may be beside the wrong rows.`;
  }
  return `${countOf(Number(result.edits?.unproven ?? 0n), "difference")} ${result.edits?.unproven === 1n ? "is of a row" : "are of rows"} whose hidden number is gone or another row's, known by the key alone.`;
}

/** editNotes say what a compare with a workbook found beside its differences. */
export function editNotes(
  table: DataTable | undefined,
  result: DataTableResult | undefined,
): Note[] {
  const edits = result?.edits;
  if (!edits) {
    return [];
  }
  const notes: Note[] = [];
  if (edits.withheld > 0n) {
    notes.push({
      id: "withheld",
      chip: `${formatCount(edits.withheld)} not found`,
      tone: "chip-warning",
      says: `${edits.withheld === 1n ? "An exported row is" : "Exported rows are"} not in the sheet as exported, and may be there under another key or in another sheet: ${edits.withheld === 1n ? "it is" : "they are"} not offered as ${edits.withheld === 1n ? "a delete" : "deletes"}.`,
    });
  }
  const unseen = table?.exported?.unseenColumns ?? [];
  if (result.deletes > 0n && unseen.length > 0) {
    notes.push({
      id: "unseen",
      chip: "not in the export",
      tone: "chip-warning",
      says: (
        <>
          A delete takes the values of <span className="mono">{listOf(unseen)}</span> too, which the
          file never had.
        </>
      ),
    });
  }
  const changed = edits.changedByExcel;
  if (changed.length > 0) {
    notes.push({
      id: "excel",
      chip: "changed by Excel",
      tone: "chip-quiet",
      says: (
        <>
          {changed.map((c, i) => (
            <span key={c.column}>
              {i > 0 && ", "}
              {countOf(Number(c.values), "value")} of <span className="mono">{c.column}</span>
            </span>
          ))}
          : digits past the 15th, leading zeros, or a format. They are no edit, and the table keeps
          its own.
        </>
      ),
    });
  }
  if (edits.conflicts > 0n) {
    notes.push({
      id: "conflicts",
      chip: countOf(Number(edits.conflicts), "conflict"),
      tone: "chip-warning",
      says: (
        <>
          The database changed {edits.conflicts === 1n ? "this row" : "these rows"} after the
          export, so {edits.conflicts === 1n ? "it is" : "they are"} not compared. Change tables,
          then Narrow, can let the file win.
        </>
      ),
    });
  }
  if (edits.changedElsewhere > 0n) {
    notes.push({
      id: "elsewhere-changed",
      chip: "kept",
      tone: "chip-quiet",
      says: (
        <>
          The database changed other values of{" "}
          {countOf(Number(edits.changedElsewhere), "updated row")} after the export. A sync writes
          only the edited ones.
        </>
      ),
    });
  }
  if (edits.hidden > 0n) {
    notes.push({
      id: "hidden",
      chip: `${formatCount(edits.hidden)} hidden`,
      tone: "chip-warning",
      says: `${edits.hidden === 1n ? "This insert or update is" : "These inserts and updates are"} from rows that the sheet hides, by a filter or by hand.`,
    });
  }
  if (edits.formulas > 0n) {
    notes.push({
      id: "formulas",
      chip: countOf(Number(edits.formulas), "formula"),
      says: "A sync writes the result that the file has stored, never the formula.",
    });
  }
  if (edits.numbered > 0n) {
    notes.push({
      id: "numbered",
      chip: `${formatCount(edits.numbered)} numbered`,
      says: (
        <>
          {edits.numbered === 1n ? "A new row has" : "New rows have"} no key in the file, and{" "}
          {edits.numbered === 1n ? "is" : "are"} numbered from{" "}
          <span className="mono">{edits.firstNumber}</span>.
        </>
      ),
    });
  }
  if (edits.notExported > 0n) {
    notes.push({
      id: "beyond",
      chip: "not exported",
      tone: "chip-quiet",
      says: `${countOf(Number(edits.notExported), "row")} of the table ${edits.notExported === 1n ? "was" : "were"} not in the export, and ${edits.notExported === 1n ? "stays as it is" : "stay as they are"}.`,
    });
  }
  return notes;
}

/** NoteItems are notes as items of a pair's list of them. */
export function NoteItems({ notes }: { notes: readonly Note[] }) {
  return notes.map(({ id, chip, tone, says }) => (
    <li key={id}>
      <span className={tone ? `chip ${tone}` : "chip"}>{chip}</span>
      <span>{says}</span>
    </li>
  ));
}
