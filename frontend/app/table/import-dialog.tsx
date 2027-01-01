import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { faFileImport } from "@fortawesome/sharp-solid-svg-icons/faFileImport";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import type { RelationDetails } from "~/gen/dbselect/v1/catalog_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { parquetRefusalOf, queryErrorOf } from "~/lib/api";
import { partly } from "~/lib/engine";
import { own } from "~/lib/events";
import { countOf, formatBytes, formatCount } from "~/lib/text";
import { useConfirmedWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import type { Field } from "./import/csv";
import { causeOf, importedText, leftText, leftTitle, RowsLeft } from "./import/left";
import {
  autoMap,
  cutText,
  mappedColumns,
  mappingProblem,
  toCells,
  type Mapping,
} from "./import/model";
import { columnNote, foundIn, ParquetChips, refusedAfter, textNote } from "./import/parquet-view";
import { ImportProgress, RowsTable } from "./import/parts";
import { rowAt, runImport, type ImportJob } from "./import/run";
import { FirstRows, TableFileFields, useTableFile } from "./import/table-file";

const LEFT_OUT = "out";

/** Refused is the row the database refused, as the file has it, by its place in the file. */
interface Refused {
  at: number;
  row: Field[];
}

/**
 * ImportDialog reads a CSV, JSON, or Parquet file into a table in three steps, each drawn once the one before it is done:
 * the file, the table column each of its columns goes to, and its first rows as they will be inserted. The file is
 * read whole before its columns are offered, so none that only a later row has is left out unsaid. Then all of it is
 * sent, a bar showing how far, and a refused row shown with its number.
 */
export function ImportDialog({
  open,
  relation,
  onClose,
  onImported,
}: {
  open: boolean;
  relation: RelationDetails;
  onClose: () => void;
  onImported: () => void;
}) {
  const { connection, traits } = useWorkspace();
  const { schema, name } = relation;
  // A column the database fills itself takes no value.
  const columns = useMemo(
    () =>
      relation.columns.filter((c) => !c.generated && c.identity !== "always").map((c) => c.name),
    [relation],
  );
  const [mapping, setMapping] = useState<Mapping>([]);
  const [emptyIsNull, setEmptyIsNull] = useState(true);
  const [sent, setSent] = useState(0);
  const [refused, setRefused] = useState<Refused | null>(null);
  const stop = useRef<AbortController | null>(null);
  const outcome = useRef<HTMLDivElement>(null);

  const run = useMutation({
    mutationFn: (job: ImportJob) => {
      stop.current = new AbortController();
      setSent(0);
      setRefused(null);
      return runImport(job, stop.current.signal, setSent);
    },
    onSuccess: ({ rows, cut }) => {
      onImported();
      if (cut.length === 0) {
        const sent = read?.found.count ?? 0;
        const skipped = rows < BigInt(sent);
        notify(importedText(rows, sent), skipped ? "warning" : "success", skipped ? 30_000 : 3000);
        close();
      }
    },
    onError: async (error, job) => {
      if (error instanceof RowsLeft) {
        onImported();
        if (error.cancelled) {
          // The dialog closed at the cancel, before how the import ended was known.
          notify(`${schema}.${name}: ${leftText(error.left)}`, "warning", 30_000);
        }
      }
      const at = Number(queryErrorOf(causeOf(error))?.row ?? 0n);
      const row = at > 0 ? await rowAt(job, at).catch(() => undefined) : undefined;
      if (row) {
        setRefused({ at, row });
      }
    },
  });
  const source = useTableFile(false, ({ found, layout }) => {
    run.reset();
    setMapping(autoMap(found.sources, columns, layout));
  });
  const { read } = source;
  const parquet = read?.found.parquet;
  const left = run.error instanceof RowsLeft ? run.error.left : undefined;
  const failure = causeOf(run.error);
  const refusal = parquetRefusalOf(failure);

  const clear = () => {
    source.clear();
    setMapping([]);
    run.reset();
  };
  const close = () => {
    stop.current?.abort();
    clear();
    onClose();
  };

  // How far the import is, and what refused it, are drawn under the steps: they are brought into sight.
  const { isPending: running, isError: failed, isSuccess: done } = run;
  useEffect(() => {
    if (running || failed || done) {
      outcome.current?.scrollIntoView({ block: "nearest" });
    }
  }, [running, failed, done]);

  const problem = mappingProblem(mapping);
  const ready = read && !source.pending && read.found.count > 0 && problem === "";
  const cancelled = run.isError && stop.current?.signal.aborted;
  const inPart = partly(traits, Capability.IMPORT);
  const confirmed = useConfirmedWrite();
  const start = () => {
    if (read) {
      const { file, layout, found } = read;
      const job: ImportJob = {
        connectionId: connection.id,
        schema,
        name,
        file,
        layout,
        parquet: found.parquet,
        sources: found.sources,
        mapping,
        emptyIsNull,
      };
      confirmed({
        title: `Import into ${schema}.${name}`,
        confirmLabel: "Import",
        lead: `This inserts the ${countOf(found.count, "row")} of ${file.name} into ${schema}.${name}. ${inPart || "Nothing is kept until the last row is."}`,
        run: () => run.mutate(job),
      });
    }
  };

  return (
    <wa-dialog
      className="import-dialog"
      label={`Import into ${schema}.${name}`}
      open={open}
      light-dismiss={!run.isPending}
      onwa-after-hide={own(close)}
    >
      <div className="import-steps" aria-busy={run.isPending}>
        <Step n={1} title="Choose a file">
          <TableFileFields
            key={String(open)}
            source={source}
            why="so none of its columns is missed"
            parquet={(file) => `Reading the columns of ${file.name}.`}
            emptyIsNull={emptyIsNull}
            disabled={run.isPending}
            onClear={clear}
            onEmptyIsNull={setEmptyIsNull}
          />
        </Step>

        {read && (
          <>
            <Step
              n={2}
              title="Match the columns"
              note={`${read.file.name}, ${formatBytes(read.file.size)}${parquet ? `, ${countOf(read.found.count, "row")}` : ""}`}
            >
              <p className="form-note text-quiet">
                Each column of the file, with its value in the first row, and the table column it
                goes to. Table columns that receive nothing take their defaults.
              </p>
              {parquet && textNote(parquet.columns) !== "" && (
                <p className="form-note text-quiet">{textNote(parquet.columns)}</p>
              )}
              <div className="import-columns">
                {mapping.map((m, i) => (
                  <wa-select
                    key={m.source}
                    label={parquet ? undefined : m.source}
                    hint={`${parquet?.columns[i] ? columnNote(parquet.columns[i]) : ""}${firstValue(read.found.rows[0]?.[i] ?? null)}`}
                    size="s"
                    value={m.column === null ? LEFT_OUT : String(columns.indexOf(m.column))}
                    disabled={run.isPending}
                    onInput={(e) => {
                      const value = String((e.target as WaSelect).value);
                      const column = value === LEFT_OUT ? null : (columns[Number(value)] ?? null);
                      setMapping(mapping.map((old, n) => (n === i ? { ...old, column } : old)));
                    }}
                  >
                    {parquet?.columns[i] && (
                      <span slot="label" className="import-source">
                        {m.source}{" "}
                        <span className="import-source-type mono">{parquet.columns[i].type}</span>{" "}
                        <ParquetChips column={parquet.columns[i]} />
                      </span>
                    )}
                    <wa-option value={LEFT_OUT}>Leave out</wa-option>
                    {columns.map((column, n) => (
                      <wa-option key={column} value={String(n)}>
                        {column}
                      </wa-option>
                    ))}
                  </wa-select>
                ))}
              </div>
            </Step>
            <Step n={3} title="Check the first rows">
              {read.found.count === 0 ? (
                <p className="import-problem">The file holds no rows.</p>
              ) : problem !== "" ? (
                <p className="import-problem">{problem}</p>
              ) : (
                <FirstRows read={read} mapping={mapping} emptyIsNull={emptyIsNull} />
              )}
            </Step>
          </>
        )}

        <div ref={outcome} className="import-outcome">
          {run.isPending && read && (
            <ImportProgress every={read.found.count} sent={sent} partly={inPart} />
          )}
          {run.data && (
            <wa-callout variant="warning" role="status">
              <span slot="icon">
                <FontAwesomeIcon icon={faTriangleExclamation} />
              </span>
              <strong>Imported {rowsText(run.data.rows)}, and some values were cut</strong>
              <p className="form-note">
                These columns keep fewer digits than the file has, no time of day, or no time zone.
              </p>
              <ul className="import-cut">
                {run.data.cut.map((c) => (
                  <li key={c.column}>{cutText(c)}</li>
                ))}
              </ul>
            </wa-callout>
          )}
          {run.isError && !cancelled && (
            <>
              <ErrorCallout
                title={left ? leftTitle(left) : "Nothing was imported"}
                error={refusal ? foundIn(refusal) : failure}
                onRetry={refusal || left ? undefined : start}
              >
                {left && <span>{leftText(left)}</span>}
                {refusal && refusedAfter(refusal) !== "" && <span>{refusedAfter(refusal)}</span>}
              </ErrorCallout>
              {refused && read && (
                <RowsTable
                  className="import-refused"
                  caption={`Row ${formatCount(refused.at)} of the file, which was refused.`}
                  columns={mappedColumns(mapping)}
                  rows={[toCells(refused.row, mapping, read.layout, emptyIsNull)]}
                />
              )}
            </>
          )}
        </div>
      </div>
      {run.isSuccess ? (
        <wa-button slot="footer" variant="brand" onClick={close}>
          Done
        </wa-button>
      ) : (
        <>
          <wa-button slot="footer" appearance="plain" onClick={close}>
            {run.isPending ? "Cancel the import" : "Cancel"}
          </wa-button>
          <wa-button
            slot="footer"
            variant="brand"
            disabled={!ready || left !== undefined}
            loading={run.isPending}
            onClick={start}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faFileImport} />
            </span>
            Import
          </wa-button>
        </>
      )}
    </wa-dialog>
  );
}

function rowsText(rows: bigint): string {
  return `${formatCount(rows)} ${rows === 1n ? "row" : "rows"}`;
}

/** Step is one part of the import, numbered in a block so the three read as an order. */
function Step({
  n,
  title,
  note,
  children,
}: {
  n: number;
  title: string;
  note?: string;
  children: ReactNode;
}) {
  return (
    <section className="import-step enter">
      <header className="section-head">
        <span className="import-step-n" aria-hidden="true">
          {n}
        </span>
        <h3 className="import-step-title">{title}</h3>
        {note && <span className="import-step-note mono truncate">{note}</span>}
      </header>
      {children}
    </section>
  );
}

/** firstValue is a file's value cut to the length of a hint. */
function firstValue(text: string | null): string {
  if (text === null) {
    return "NULL";
  }
  return text.length > 40 ? `${text.slice(0, 40)}…` : text === "" ? "an empty string" : text;
}
