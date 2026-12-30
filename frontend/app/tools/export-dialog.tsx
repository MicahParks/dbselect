import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faCircleInfo } from "@fortawesome/sharp-solid-svg-icons/faCircleInfo";
import { faFileExport } from "@fortawesome/sharp-solid-svg-icons/faFileExport";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMemo, useState } from "react";

import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import { ExportFormat } from "~/gen/dbselect/v1/dbselect_service_pb";
import { sourceTable } from "~/grid/source";
import { client, writesToConfirm } from "~/lib/api";
import { desktop } from "~/lib/desktop";
import { typed } from "~/lib/events";
import { countUsage } from "~/lib/reporting";
import { countOf, formatBytes } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { useAskWrite } from "~/workspace/confirm-writes";
import { useUnit, useWorkspace } from "~/workspace/context";
import {
  exportName,
  formatsOf,
  requestOf,
  shownText,
  waitsFor,
  type Options,
  type Statement,
} from "./export";
import { running } from "./lifecycle";
import { reformatted } from "./model";
import { PathField } from "./parts";
import { useExportRun, type ExportRun } from "./run";
import { Going, Outcome } from "./run-view";
import { FormatField, RunFooter, ToolDialog } from "./tool-dialog";

/**
 * ExportDialog writes every row a statement returns to a file on the machine dbSelect runs on. The binary runs
 * the statement again, on a connection of its own, and writes the rows as they arrive, so the result is never
 * held on the page: the dialog takes the format and the file, then shows the rows and bytes written until the
 * file is whole, and Cancel stops it.
 */
export function ExportDialog({
  open,
  round,
  statement,
}: {
  open: boolean;
  /** round counts the openings: each starts the form afresh. */
  round: number;
  /** statement is what the dialog was opened on; it keeps the last through its closing. */
  statement?: Statement;
}) {
  const { connection } = useWorkspace();
  const exporting = useExportRun(connection.id, round);
  const [last, setLast] = useState(statement);
  if (statement && statement !== last) {
    setLast(statement);
  }
  return (
    <ToolDialog kind="export" open={open} label="Export all rows to file" run={exporting.run}>
      {last && <Form key={round} statement={last} exporting={exporting} />}
    </ToolDialog>
  );
}

function Form({ statement, exporting }: { statement: Statement; exporting: ExportRun }) {
  const { connection, traits } = useWorkspace();
  const unit = useUnit();
  const { run } = exporting;
  const text = shownText(statement);
  const formats = useMemo(() => formatsOf(connection.engine), [connection.engine]);
  const [options, setOptions] = useState<Options>(() => ({
    format: formats[0]!,
    table: sourceTable(text ?? "", traits?.editorDialect ?? "") ?? "table",
    path: "",
    chosen: "",
  }));
  const { format, table, path } = options;
  const set = (change: Partial<Options>) => setOptions((now) => ({ ...now, ...change }));

  const pick = desktop()?.pickSaveFile;
  const named = exportName(connection.database, format.extension);
  const choose = async () => {
    const picked = await pick?.("export", named, format.extension);
    if (picked) {
      set({ path: picked, chosen: picked });
    }
  };
  const askWrite = useAskWrite();
  const start = (writesConfirmed = false) => {
    if (!writesConfirmed) {
      countUsage(Feature.EXPORTS);
    }
    exporting.start(async function* (queryId, signal) {
      try {
        yield* client.exportQuery(
          requestOf(connection.id, queryId, statement, options, writesConfirmed),
          { signal },
        );
      } catch (err) {
        const writes = writesToConfirm(err);
        if (writes) {
          askWrite({
            title: `Export a ${unit} that may write`,
            confirmLabel: "Export it",
            lead: `This ${unit} may write, and nothing has run yet. The export runs it again, writes and all:`,
            statements: writes.map((w) => w.sql),
            run: () => start(true),
          });
        }
        throw err;
      }
    });
  };
  const going = running(run);
  const written = run.rows > 0n || run.bytes > 0n;

  return (
    <>
      {run.phase === "idle" ? (
        <div className="tool-form">
          <wa-callout variant="neutral">
            <span slot="icon">
              <FontAwesomeIcon icon={faCircleInfo} />
            </span>
            dbSelect runs {text === undefined ? `the ${unit} at the cursor` : `this ${unit}`} again,
            on a connection of its own, and writes every row to the file as it arrives. That run
            sees nothing this tab has not committed, nor its temporary tables or session settings.
          </wa-callout>
          {text !== undefined && (
            <SqlText text={text.trim()} label="What runs again" className="export-statement" />
          )}
          <FormatField
            formats={formats}
            value={format.id}
            onChange={(id) => {
              const next = formats.find((f) => f.id === id);
              if (next) {
                set({ format: next, path: reformatted(path, format, next) });
              }
            }}
          />
          {format.format === ExportFormat.SQL && (
            <wa-input
              label="Table name"
              className="mono-value"
              autocomplete="off"
              spellcheck={false}
              value={table}
              onInput={(e) => set({ table: typed(e) })}
            >
              <span slot="hint">
                What the INSERT statements fill, written as the database's SQL takes it: quote it
                yourself where its name needs quoting.
              </span>
            </wa-input>
          )}
          <PathField
            label="File"
            placeholder={pick ? "Choose a file, or type its path" : `/path/to/${named}`}
            value={path}
            hint={
              pick
                ? "A path on this machine. A path typed never replaces a file: only the one chosen here does, once you have agreed to it."
                : "A path on the machine dbSelect runs on. A file that is already there is never replaced."
            }
            onChange={(next) => set({ path: next })}
            onChoose={pick ? () => void choose() : undefined}
          />
        </div>
      ) : (
        <div className="tool-run" data-busy={going ? "true" : undefined} aria-busy={going}>
          {going && (
            <Going label="Exporting the rows">
              {run.phase === "cancelling"
                ? "Stopping the export…"
                : written
                  ? `${countOf(Number(run.rows), "row")}, ${formatBytes(run.bytes)} written.`
                  : "Waiting for the database's first rows…"}
            </Going>
          )}
          <Outcome
            run={run}
            done={
              <span>
                <strong>
                  Exported {countOf(Number(run.rows), "row")}, {formatBytes(run.bytes)}.
                </strong>{" "}
                The file is <span className="mono tool-file">{run.path}</span>.
              </span>
            }
            kept={
              written || run.phase === "cancelled"
                ? "Nothing was kept: an export that stops deletes the file it was writing."
                : undefined
            }
            title={written ? "The export did not finish" : "The export did not start"}
            error={run.error ?? new Error("The export stopped without saying how it ended.")}
            onRetry={() => start()}
          />
        </div>
      )}
      <RunFooter
        kind="export"
        tool={exporting}
        action="Export"
        icon={faFileExport}
        why={waitsFor(options, pick !== undefined)}
        onStart={() => start()}
      />
    </>
  );
}
