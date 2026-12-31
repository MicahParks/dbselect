import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { faDownload } from "@fortawesome/sharp-solid-svg-icons/faDownload";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useRef, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { notify } from "~/components/toast";
import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import { TileState } from "~/gen/dbselect/v1/dashboard_service_pb";
import { dashboardClient } from "~/lib/api";
import { useFocusOnMount } from "~/lib/autofocus";
import { downloadFile, fileNameOf } from "~/lib/download";
import { own } from "~/lib/events";
import { countUsage } from "~/lib/reporting";
import { countOf, formatCount } from "~/lib/text";
import type { ExportedTile } from "./export";

const checked = (event: Event) => (event.target as WaCheckbox).checked;

const width = { "--width": "min(38rem, calc(100vw - 2 * var(--wa-space-s)))" };

/** ShownTile is what the dialog says of a tile before it is exported. */
export interface ShownTile {
  state: TileState;
  /** rows are how many its table would hold. */
  rows: number;
}

/**
 * ExportDashboard writes the dashboard as the screen shows it to one HTML file. It says what the file's reader will
 * see, and leaves the SQL and the connection's name out unless they are ticked, each time it opens.
 */
export function ExportDashboard({
  title,
  connection,
  tiles,
  exported,
  onRun,
  onClose,
}: {
  title: string;
  connection: string;
  tiles: ShownTile[];
  /** exported draws every tile for the file, until signal stops it. */
  exported: (signal: AbortSignal) => Promise<ExportedTile[]>;
  /** onRun runs every chart's statement. */
  onRun: () => void;
  onClose: () => void;
}) {
  const [open, setOpen] = useState(true);
  const [includeSql, setIncludeSql] = useState(false);
  const [includeConnection, setIncludeConnection] = useState(false);
  const [writing, setWriting] = useState(false);
  const stop = useRef<AbortController | null>(null);
  const first = useFocusOnMount<WaCheckbox>();
  const write = useMutation({
    mutationFn: async () => {
      countUsage(Feature.EXPORTS);
      const { signal } = (stop.current = new AbortController());
      setWriting(false);
      const drawn = await exported(signal);
      setWriting(true);
      const { html } = await dashboardClient.exportDashboard(
        {
          title,
          // What is not ticked never leaves the window.
          connection: includeConnection ? connection : "",
          includeConnection,
          includeSql,
          tiles: drawn.map((t) => (includeSql ? t : { ...t, sql: "" })),
        },
        { signal },
      );
      signal.throwIfAborted();
      const file = `${fileNameOf(title, "dashboard")}.html`;
      downloadFile(file, "text/html", html);
      return file;
    },
    onSuccess: (file) => {
      setOpen(false);
      notify(`Exported ${title} as ${file}`);
    },
    onError: () => {
      if (stop.current?.signal.aborted) {
        notify("Export stopped. No file was written.", "neutral");
      }
    },
  });
  const stopped = stop.current?.signal.aborted;
  const count = (state: TileState) => tiles.filter((t) => t.state === state).length;
  const read = count(TileState.READ);
  const waiting = count(TileState.UNSPECIFIED);
  const without = [
    { n: count(TileState.FAILED), words: "failed" },
    { n: waiting, words: "still running" },
    { n: count(TileState.GONE), words: "deleted" },
  ].filter((w) => w.n > 0);
  const rows = tiles.reduce((n, t) => n + t.rows, 0);
  return (
    <wa-dialog
      label="Export dashboard as HTML"
      style={width}
      open={open}
      light-dismiss={!write.isPending}
      onwa-hide={own((e) => {
        if (write.isPending && open) {
          e.preventDefault();
        }
      })}
      onwa-after-hide={own(onClose)}
    >
      <div className="wa-stack wa-gap-m" data-busy={write.isPending}>
        <p className="export-lead">
          One file that opens in any browser, with no network.{" "}
          <strong>Anyone who has the file can read everything in it.</strong>
        </p>
        <fieldset className="pick-list">
          <legend>In the file</legend>
          <ul className="export-holds">
            <li>The title, {title}</li>
            <li>Each chart as a picture, drawn for light and for dark</li>
            <li>Each chart's numbers: only the columns it draws, {countOf(rows, "row")} in all</li>
            <li>When each chart was read</li>
          </ul>
          <wa-checkbox
            ref={first}
            checked={includeSql}
            disabled={write.isPending}
            onInput={(e) => setIncludeSql(checked(e))}
          >
            The SQL of each chart
            <span slot="hint">
              Shows table and column names, and any value written in a statement.
            </span>
          </wa-checkbox>
          <wa-checkbox
            checked={includeConnection}
            disabled={write.isPending}
            onInput={(e) => setIncludeConnection(checked(e))}
          >
            The connection's name
            <span slot="hint">
              <span className="mono">{connection}</span>. Its host, login, and password are never in
              the file.
            </span>
          </wa-checkbox>
        </fieldset>
        <div className="wa-stack wa-gap-xs">
          <ul className="danger-facts" aria-label="The charts">
            <li className="chip">{countOf(tiles.length, "chart")}</li>
            {read > 0 && <li className="chip chip-quiet">{formatCount(read)} read</li>}
            {without.map(({ n, words }) => (
              <li key={words} className="chip chip-warning">
                {formatCount(n)} {words}
              </li>
            ))}
          </ul>
          {read === 0 ? (
            <div className="export-empty">
              <p className="form-note">No chart has numbers yet. Run the dashboard, then export.</p>
              <wa-button size="s" appearance="outlined" disabled={waiting > 0} onClick={onRun}>
                Run again
              </wa-button>
            </div>
          ) : (
            without.length > 0 && (
              <p className="form-note">
                A chart without numbers is in the file as a note, with no picture.
              </p>
            )
          )}
          <p className="text-quiet form-note">
            The dashboard is exported as it is drawn now, unsaved changes included. No statement
            runs again.
          </p>
        </div>
        {write.isPending ? (
          <Busy>
            {writing
              ? "Writing the file…"
              : `Drawing ${countOf(read, "chart")} for light and dark…`}
          </Busy>
        ) : (
          waiting > 0 && (
            <Busy timed={false}>Waiting for {countOf(waiting, "chart")} to finish running…</Busy>
          )
        )}
        {write.error && !stopped && (
          <ErrorCallout
            title="Nothing was exported"
            error={write.error}
            onRetry={() => write.mutate()}
          >
            No file was written.
          </ErrorCallout>
        )}
      </div>
      <wa-button
        slot="footer"
        appearance="plain"
        onClick={() => (write.isPending ? stop.current?.abort() : setOpen(false))}
      >
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        disabled={read === 0}
        loading={write.isPending}
        onClick={() => !write.isPending && write.mutate()}
      >
        <span slot="start">
          <FontAwesomeIcon icon={faDownload} />
        </span>
        Export
      </wa-button>
    </wa-dialog>
  );
}
