import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { type Chart, ChartAuthor } from "~/gen/dbselect/v1/chart_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import type { Unclaimed } from "~/lib/claims";
import { can, engineName } from "~/lib/engine";
import { useWorkspace } from "~/workspace/context";
import { ClaimButton } from "./claim";

/** ChartStatement is what a chart's tab says of its statement: the SQL, where it runs, how, and where it is kept. */
export function ChartStatement({
  chart,
  unclaimed,
  onOpenInQuery,
}: {
  chart: Chart;
  /** unclaimed is set where the chart's run told that its author has to be known. */
  unclaimed?: Unclaimed;
  onOpenInQuery: () => void;
}) {
  const { connection } = useWorkspace();
  return (
    <div className="pane-scroll chart-statement">
      <div className="section-head">
        <h2 className="eyebrow">Statement</h2>
        <div className="section-head-actions">
          <wa-copy-button value={chart.sql} copy-label="Copy"></wa-copy-button>
          <wa-button size="s" appearance="outlined" onClick={onOpenInQuery}>
            <span slot="start">
              <FontAwesomeIcon icon={faTerminal} />
            </span>
            Open in a query tab
          </wa-button>
        </div>
      </div>
      <pre className="chart-sql mono" role="region" tabIndex={0} aria-label="The chart's statement">
        {chart.sql}
      </pre>
      <dl className="facts">
        <dt>Runs on</dt>
        <dd>{chart.connection || connection.savedName}</dd>
        <dt>How</dt>
        <dd>
          {can(connection, Capability.AI_READ_ONLY)
            ? "Run as a read-only query: the database refuses it if it writes."
            : `Run as written: ${engineName(connection.engine)} cannot hold a statement read-only.`}
        </dd>
        {chart.author === ChartAuthor.UNSPECIFIED &&
          (unclaimed || !can(connection, Capability.AI_READ_ONLY)) && (
            <>
              <dt>Written by</dt>
              <dd className="claim-fact">
                <span>
                  Not known: the chart was saved before dbSelect 1.3.0, which began to note it. It
                  runs as the connection's AI login, which may see fewer rows than yours, and where
                  there is none it waits until you say it's yours.
                </span>
                <ClaimButton chart={chart} small />
              </dd>
            </>
          )}
        {chart.author === ChartAuthor.AI_CLIENT && (
          <>
            <dt>Written by</dt>
            <dd>An AI client, so it runs as the connection's AI login where there is one.</dd>
          </>
        )}
        <dt>Kept</dt>
        <dd>
          {chart.file ? (
            <>
              In the folder, as <span className="mono">{chart.file.path}</span>.
            </>
          ) : chart.saved ? (
            "In dbSelect's config file."
          ) : (
            "In memory, until it is saved or dbSelect stops."
          )}
        </dd>
      </dl>
    </div>
  );
}
