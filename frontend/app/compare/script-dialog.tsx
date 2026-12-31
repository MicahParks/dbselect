import { countOf } from "~/lib/text";
import type { DataCompare } from "./data-store";
import { SaveDialog } from "./save-dialog";

/**
 * ScriptDialog writes the checked rows as SQL to a file: every statement a sync of them would run, however many, where
 * a query tab is handed only a script short enough to edit.
 */
export function ScriptDialog({
  open,
  round,
  store,
  rows,
  what,
  name,
  onClose,
}: {
  open: boolean;
  round: number;
  store: DataCompare;
  /** rows is how many rows are checked, and what says them by kind. */
  rows: number;
  what: string;
  /** name is what the file is offered as. */
  name: string;
  onClose: () => void;
}) {
  return (
    <SaveDialog
      open={open}
      round={round}
      label="Save the checked rows as SQL"
      named={name}
      extension=".sql"
      going="Writing the SQL file"
      told={(n) => `${countOf(n, "row")} written as SQL.`}
      done={(n) => `Wrote ${countOf(n, "row")} as SQL.`}
      write={(path, overwrite, signal) => store.write(path, overwrite, signal)}
      onClose={onClose}
    >
      The file holds every statement a sync of the {countOf(rows, "checked row")} would run: {what}.
      It checks no row before it writes it, so run it on the target as it was compared. Nothing is
      written to the database now.
    </SaveDialog>
  );
}
