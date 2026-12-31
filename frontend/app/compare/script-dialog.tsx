import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { faCircleInfo } from "@fortawesome/sharp-solid-svg-icons/faCircleInfo";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useLayoutEffect, useReducer, useRef, useState } from "react";

import { desktop } from "~/lib/desktop";
import { own } from "~/lib/events";
import { countOf } from "~/lib/text";
import { follow, running } from "~/tools/lifecycle";
import { PathField } from "~/tools/parts";
import { Going, Outcome } from "~/tools/run-view";
import { idleScript, reduceScript } from "./data-run";
import type { DataCompare } from "./data-store";

/**
 * ScriptDialog writes the checked rows as SQL to a file on the machine dbSelect runs on: every statement a sync
 * of them would run, however many, where a query tab is handed only a script short enough to edit.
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
  /** round counts the openings: each starts the form afresh. */
  round: number;
  store: DataCompare;
  /** rows is how many rows are checked, and what says them by kind. */
  rows: number;
  what: string;
  /** name is what the file is offered as. */
  name: string;
  onClose: () => void;
}) {
  const [run, dispatch] = useReducer(reduceScript, idleScript);
  const [path, setPath] = useState("");
  // The path the OS save dialog gave, which asked before replacing a file there.
  const [chosen, setChosen] = useState("");
  const stop = useRef<AbortController | null>(null);
  useLayoutEffect(() => {
    dispatch({ type: "reset" });
    setPath("");
    setChosen("");
  }, [round]);
  useEffect(() => () => stop.current?.abort(), []);

  const busy = running(run);
  const file = path.trim();
  const pick = desktop()?.pickSaveFile;
  const choose = async () => {
    const picked = await pick?.("export", name, ".sql");
    if (picked) {
      setPath(picked);
      setChosen(picked);
    }
  };
  const start = () => {
    const mine = new AbortController();
    stop.current = mine;
    dispatch({ type: "start", time: Date.now() });
    follow(
      store.write(file, chosen !== "" && file === chosen, mine.signal),
      (events) => dispatch({ type: "events", events }),
      (error) =>
        dispatch({ type: "closed", time: Date.now(), cancelled: mine.signal.aborted, error }),
    );
  };
  const cancel = () => {
    dispatch({ type: "cancelling" });
    stop.current?.abort();
  };
  const why = file === "" ? (pick ? "Choose the file to write." : "Name the file to write.") : "";

  return (
    <wa-dialog
      className="tool-dialog"
      label="Save the checked rows as SQL"
      open={open}
      light-dismiss={!busy}
      onwa-hide={own((event) => {
        if (busy && open) {
          event.preventDefault();
        }
      })}
      onwa-after-hide={own(onClose)}
    >
      {run.phase === "idle" ? (
        <div className="tool-form">
          <wa-callout variant="neutral">
            <span slot="icon">
              <FontAwesomeIcon icon={faCircleInfo} />
            </span>
            The file holds every statement a sync of the {countOf(rows, "checked row")} would run:{" "}
            {what}. It checks no row before it writes it, so run it on the target as it was
            compared. Nothing is written to the database now.
          </wa-callout>
          <PathField
            label="File"
            placeholder={pick ? "Choose a file, or type its path" : `/path/to/${name}`}
            value={path}
            hint={
              pick
                ? "A path on this machine. A path typed never replaces a file: only the one chosen here does, once you have agreed to it."
                : "A path on the machine dbSelect runs on. A file that is already there is never replaced."
            }
            onChange={setPath}
            onChoose={pick ? () => void choose() : undefined}
          />
        </div>
      ) : (
        <div className="tool-run" data-busy={busy ? "true" : undefined} aria-busy={busy}>
          {busy && (
            <Going label="Writing the SQL file">
              {run.phase === "cancelling"
                ? "Stopping…"
                : `${countOf(Number(run.rows), "row")} written as SQL.`}
            </Going>
          )}
          <Outcome
            run={run}
            done={
              <span>
                <strong>Wrote {countOf(Number(run.rows), "row")} as SQL.</strong> The file is{" "}
                <span className="mono tool-file">{run.script?.path}</span>.
              </span>
            }
            kept="Nothing was kept: a file that is not written whole is deleted."
            title="The file was not written"
            error={run.error ?? new Error("The writing stopped without saying how it ended.")}
            onRetry={start}
          />
        </div>
      )}
      {run.phase === "idle" ? (
        <>
          {why !== "" && (
            <span slot="footer" className="tool-why">
              {why}
            </span>
          )}
          <wa-button slot="footer" appearance="plain" onClick={onClose}>
            Cancel
          </wa-button>
          <wa-button slot="footer" variant="brand" disabled={why !== ""} onClick={start}>
            <span slot="start">
              <FontAwesomeIcon icon={faFloppyDisk} />
            </span>
            Save
          </wa-button>
        </>
      ) : busy ? (
        <wa-button
          slot="footer"
          appearance="outlined"
          variant="danger"
          loading={run.phase === "cancelling"}
          onClick={cancel}
        >
          Cancel the save
        </wa-button>
      ) : (
        <>
          {run.phase !== "done" && (
            <wa-button slot="footer" appearance="plain" onClick={() => dispatch({ type: "reset" })}>
              Back to the file
            </wa-button>
          )}
          <wa-button
            slot="footer"
            variant={run.phase === "done" ? "brand" : "neutral"}
            onClick={onClose}
          >
            Close
          </wa-button>
        </>
      )}
    </wa-dialog>
  );
}
