import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { useState } from "react";

import { SaveDialog } from "~/compare/save-dialog";
import { client } from "~/lib/api";
import { countOf, listOf } from "~/lib/text";
import type { columnFilters } from "./filters";

/** EditExport is a table whose rows are exported, and the filter over them, empty where there is none. */
export interface EditExport {
  connectionId: string;
  schema: string;
  table: string;
  filters: ReturnType<typeof columnFilters>;
  where: string;
}

/**
 * EditExportDialog writes a table's rows to an Excel workbook that a compare reads back: it keeps the rows as they are
 * now as well, so that what is edited is told from what Excel or the database changes.
 */
export function EditExportDialog({
  open,
  round,
  of,
  onClose,
}: {
  open: boolean;
  round: number;
  of: EditExport;
  onClose: () => void;
}) {
  const [every, setEvery] = useState(false);
  const filtered = of.filters.length > 0 || of.where !== "";
  return (
    <SaveDialog
      open={open}
      round={round}
      label="Export to edit in Excel"
      named={`${of.table}.xlsx`}
      extension=".xlsx"
      going="Writing the workbook"
      told={(n) => `${countOf(n, "row")} written.`}
      done={(n) => `Wrote ${countOf(n, "row")}.`}
      note={(wrote) => {
        const left = wrote && "leftOut" in wrote ? wrote.leftOut.map((c) => c.column) : [];
        const hidden = wrote && "hidden" in wrote ? wrote.hidden : "";
        return (
          <>
            Once it is edited and saved, bring it back with <b>Compare with a file…</b> in the
            table's menu.
            {left.length > 0 && (
              <>
                {" "}
                Not in the file, since {left.length === 1 ? "it" : "they"} cannot be written back:{" "}
                <span className="mono">{listOf(left)}</span>.
              </>
            )}
            {hidden && <> It may not have all the table holds: {hidden}.</>}
          </>
        );
      }}
      fields={
        filtered && (
          <wa-checkbox
            checked={!every}
            onInput={(e) => setEvery(!(e.target as WaCheckbox).checked)}
          >
            Only the rows the filter finds
          </wa-checkbox>
        )
      }
      write={(path, overwrite, signal) =>
        client.exportForEditing(
          {
            connectionId: of.connectionId,
            schema: of.schema,
            table: of.table,
            filters: every ? [] : of.filters,
            where: every ? "" : of.where,
            path,
            overwrite,
          },
          { signal },
        )
      }
      onClose={onClose}
    >
      {filtered && !every ? "The rows the filter finds in" : "Every row of"}{" "}
      <strong>{of.table}</strong>, to edit in Excel or LibreOffice and bring back. The file also
      keeps the values as they are now, in a hidden sheet: whoever has it can read them, those
      deleted from the visible sheet too.
    </SaveDialog>
  );
}
