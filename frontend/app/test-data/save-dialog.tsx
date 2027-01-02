import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { useState } from "react";

import { notify } from "~/components/toast";
import { errorMessage } from "~/lib/api";
import { fileNameOf } from "~/lib/download";
import { own } from "~/lib/events";
import { countOf } from "~/lib/text";
import { SavePath } from "~/tools/parts";
import type { TestData } from "./store";

/** fileOf is a path's file, by which a sentence calls it. */
export function fileOf(path: string): string {
  return path.split(/[/\\]/).at(-1) || path;
}

/** SaveDialog asks where the plan's rows are written as SQL. The file is written behind the plan, which says how far. */
export function SaveDialog({
  open,
  schema,
  rows,
  store,
  onClose,
}: {
  open: boolean;
  schema: string;
  rows: number;
  store: TestData;
  onClose: () => void;
}) {
  const [file, setFile] = useState({ path: "", chosen: "" });
  const save = () => {
    onClose();
    store.save(file.path, file.chosen !== "" && file.chosen === file.path, (written) => {
      if (written === undefined) {
        notify("The file was not saved.", "warning");
      } else if ("error" in written) {
        notify(`The SQL could not be saved: ${errorMessage(written.error)}`, "danger", 8000);
      } else {
        notify(
          `Saved ${countOf(written.rows, "row")} to ${fileOf(written.path)}. Nothing was filled.`,
        );
      }
    });
  };
  return (
    <wa-dialog
      label="Save the test data as SQL"
      className="confirm-dialog"
      open={open}
      light-dismiss
      onwa-after-hide={own(onClose)}
    >
      <div className="stage-form">
        <p className="stage-note">
          The same {countOf(rows, "row")} a fill would add, as INSERT statements in one file.
          Nothing is written to the database.
        </p>
        <SavePath
          named={`${fileNameOf(`${schema} test data`, "test data")}.sql`}
          extension=".sql"
          value={file.path}
          onChange={(change) => setFile((now) => ({ ...now, ...change }))}
        />
      </div>
      <wa-button slot="footer" appearance="plain" onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button slot="footer" variant="brand" disabled={file.path.trim() === ""} onClick={save}>
        Save as SQL
      </wa-button>
    </wa-dialog>
  );
}
