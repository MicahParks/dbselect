import { countOf } from "~/lib/text";
import { pairName } from "./data-plan";
import type { DataCompare, DataState } from "./data-store";
import type { FileSides } from "./files";
import { SaveDialog } from "./save-dialog";

/**
 * ReportDialog writes every difference of a pair to a CSV file, where the screen lists the first of each kind. The pair
 * is read again for it, so what is written is not what is held.
 */
export function ReportDialog({
  open,
  round,
  store,
  state,
  place,
  files,
  onClose,
}: {
  open: boolean;
  round: number;
  store: DataCompare;
  state: DataState;
  /** place is the pair's in the compare. */
  place: number;
  files: FileSides;
  onClose: () => void;
}) {
  const table = state.run.tables[place];
  if (!table) {
    return null;
  }
  return (
    <SaveDialog
      open={open}
      round={round}
      label="Save a report of the differences"
      named={`${table.target}-differences.csv`}
      extension=".csv"
      going="Writing the report"
      told={(n) =>
        n === 0 ? "Reading both sides again…" : `${countOf(n, "line")} of the report written.`
      }
      done={(n) => `Wrote ${countOf(n, "difference")}.`}
      write={(path, overwrite, signal) => store.report(place, path, overwrite, signal)}
      onClose={onClose}
    >
      dbSelect compares <strong>{pairName(table)}</strong> again as it was compared here
      {files.target ? "" : ", with the table's rows as they are now"}, and writes every difference
      to a CSV file, not only those listed: a line for each value that differs, and for each row
      that is on one side alone, repeats a key, or was not compared.
    </SaveDialog>
  );
}
