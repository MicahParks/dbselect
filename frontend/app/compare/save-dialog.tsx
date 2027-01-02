import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faCircleInfo } from "@fortawesome/sharp-solid-svg-icons/faCircleInfo";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useLayoutEffect, useState } from "react";

import { desktop, type Extension } from "~/lib/desktop";
import { running } from "~/tools/lifecycle";
import { SavePath } from "~/tools/parts";
import { useRun } from "~/tools/run";
import { Going, Outcome } from "~/tools/run-view";
import { RunFooter, ToolDialog } from "~/tools/tool-dialog";
import { idleScript, reduceScript, type ScriptRun, type Wrote } from "./data-run";

const scriptRuns = { idle: idleScript, reduce: reduceScript };

/**
 * SaveDialog names a file on the machine dbSelect runs on and writes it from a compare: its checked rows as SQL, or a
 * report of a pair. What stops before its end leaves no file.
 */
export function SaveDialog({
  open,
  round,
  label,
  named,
  extension,
  going,
  told,
  done,
  note,
  fields,
  write,
  onClose,
  children,
}: {
  open: boolean;
  /** round counts the openings: each starts the form afresh. */
  round: number;
  label: string;
  /** named is what the file is offered as. */
  named: string;
  extension: Extension;
  /** going names the run, told says how far it is by the rows written, and done what it wrote. */
  going: string;
  told: (rows: number) => string;
  done: (rows: number) => string;
  /** note says more of what was written. */
  note?: (wrote: ScriptRun["script"]) => ReactNode;
  write: (path: string, overwrite: boolean, signal: AbortSignal) => AsyncIterable<Wrote>;
  onClose: () => void;
  /** fields are what else is asked, above the file's name. */
  fields?: ReactNode;
  /** children say what the file will hold. */
  children: ReactNode;
}) {
  const tool = useRun(scriptRuns, round);
  const { run } = tool;
  const [path, setPath] = useState("");
  // The path the OS save dialog gave, which asked before replacing a file there.
  const [chosen, setChosen] = useState("");
  useLayoutEffect(() => {
    setPath("");
    setChosen("");
  }, [round]);

  const busy = running(run);
  const file = path.trim();
  const pick = desktop()?.pickSaveFile;
  const start = () =>
    tool.start((_, signal) => write(file, chosen !== "" && file === chosen, signal));
  const why = file === "" ? (pick ? "Choose the file to write." : "Name the file to write.") : "";

  return (
    <ToolDialog label={label} open={open} busy={busy} onClose={onClose}>
      {run.phase === "idle" ? (
        <div className="tool-form">
          <wa-callout variant="neutral">
            <span slot="icon">
              <FontAwesomeIcon icon={faCircleInfo} />
            </span>
            {children}
          </wa-callout>
          {fields}
          <SavePath
            named={named}
            extension={extension}
            value={path}
            onChange={(change) => {
              setPath(change.path);
              if (change.chosen !== undefined) {
                setChosen(change.chosen);
              }
            }}
          />
        </div>
      ) : (
        <div className="tool-run" data-busy={busy ? "true" : undefined} aria-busy={busy}>
          {busy && (
            <Going label={going}>
              {run.phase === "cancelling" ? "Stopping…" : told(Number(run.rows))}
            </Going>
          )}
          <Outcome
            run={run}
            done={
              <span>
                <strong>{done(Number(run.rows))}</strong> The file is{" "}
                <span className="mono tool-file">{run.script?.path}</span>.{" "}
                {run.phase === "done" && note?.(run.script)}
              </span>
            }
            kept="Nothing was kept: a file that is not written whole is deleted."
            title="The file was not written"
            error={run.error ?? new Error("The writing stopped without saying how it ended.")}
            onRetry={start}
          />
        </div>
      )}
      <RunFooter
        noun="save"
        asked="the file"
        tool={tool}
        action="Save"
        icon={faFloppyDisk}
        why={why}
        onStart={start}
        onClose={onClose}
      />
    </ToolDialog>
  );
}
