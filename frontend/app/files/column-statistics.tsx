import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faChartSimple } from "@fortawesome/sharp-solid-svg-icons/faChartSimple";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import type { ColumnSummary } from "~/gen/dbselect/v1/files_pb";
import { MetaGrid } from "~/grid/meta-grid";
import { client } from "~/lib/api";
import { summaryRow } from "./model";

const wide = [
  { field: "name", label: "Column", flex: 1.2, minWidth: 120, mono: true },
  { field: "empty", label: "Empty", flex: 1, minWidth: 90 },
  { field: "distinct", label: "Distinct", flex: 1, minWidth: 90 },
  { field: "least", label: "Least", flex: 1.4, minWidth: 110, mono: true },
  { field: "greatest", label: "Greatest", flex: 1.4, minWidth: 110, mono: true },
  { field: "sum", label: "Sum", flex: 1.2, minWidth: 100, mono: true },
];
const narrow = [
  {
    field: "name",
    label: "Column",
    flex: 1,
    minWidth: 150,
    mono: true,
    under: [
      { field: "empty", label: "empty" },
      { field: "distinct", label: "distinct" },
      { field: "least", label: "least", mono: true },
      { field: "greatest", label: "greatest", mono: true },
      { field: "sum", label: "sum", mono: true },
    ],
  },
];

/**
 * ColumnStatistics is what each column of a file holds. The whole file is read for each column, so it waits to be
 * asked, and reads one column after another. A file opened again is another to it, by its key.
 */
export function ColumnStatistics({
  connectionId,
  table,
  columns,
  tight,
}: {
  connectionId: string;
  table: string;
  columns: readonly string[];
  tight: boolean;
}) {
  const [asked, setAsked] = useState(false);
  const [read, setRead] = useState<ColumnSummary[]>([]);
  const [error, setError] = useState<unknown>(null);
  const column = columns[read.length];
  const reading = asked && error === null && column !== undefined;

  useEffect(() => {
    if (!reading) {
      return;
    }
    const stop = new AbortController();
    client.summarizeFileColumn({ connectionId, table, column }, { signal: stop.signal }).then(
      ({ summary }) => summary && setRead((before) => [...before, summary]),
      (err: unknown) => !stop.signal.aborted && setError(err),
    );
    return () => stop.abort();
  }, [reading, connectionId, table, column]);

  if (!asked) {
    return (
      <div className="file-statistics">
        <p className="section-note">
          How many values each column has, its least and greatest, and the sum of its numbers.
          dbSelect reads the whole file for each column.
        </p>
        <wa-button size="s" appearance="outlined" onClick={() => setAsked(true)}>
          <span slot="start">
            <FontAwesomeIcon icon={faChartSimple} />
          </span>
          Read statistics
        </wa-button>
      </div>
    );
  }
  return (
    <div className="file-statistics">
      {read.length > 0 && (
        <MetaGrid
          label="Statistics"
          columns={tight ? narrow : wide}
          rows={read.map((summary, i) => summaryRow(columns[i] ?? "", summary))}
          narrow={tight}
        />
      )}
      {reading && (
        <Busy>
          Reading {column}, {read.length + 1} of {columns.length} columns…
        </Busy>
      )}
      {error !== null && (
        <ErrorCallout
          title="The statistics were not read"
          error={error}
          onRetry={() => setError(null)}
        />
      )}
    </div>
  );
}
