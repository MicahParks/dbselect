import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faFileImport } from "@fortawesome/sharp-solid-svg-icons/faFileImport";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import type { RelationDetails } from "~/gen/dbselect/v1/catalog_pb";
import { queryErrorOf } from "~/lib/api";
import { own } from "~/lib/events";
import { countOf, formatBytes, formatCount } from "~/lib/text";
import { useConfirmedWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import {
  autoMap,
  mappedColumns,
  mappingProblem,
  sample,
  sniff,
  toCells,
  type Layout,
  type Mapping,
  type Sample,
} from "./import/model";
import {
  FileField,
  ImportProgress,
  LayoutFields,
  PREVIEW_ROWS,
  previewCaption,
  RowsTable,
  SAMPLE_BYTES,
} from "./import/parts";
import { head, runImport, type Progress } from "./import/run";

const LEFT_OUT = "out";

interface Chosen {
  file: File;
  /** text is the file's start, and whole says it is all of the file. */
  text: string;
  whole: boolean;
}

function read(chosen: Chosen, layout: Layout): { sample?: Sample; error?: unknown } {
  try {
    return { sample: sample(chosen.text, layout, chosen.whole) };
  } catch (error) {
    return { error };
  }
}

/**
 * ImportDialog reads a CSV or JSON file into a table in three steps, each drawn once the one before it is done:
 * the file, the table column each of its columns goes to, and its first rows as they will be inserted. Then all
 * of it is sent, a bar showing how far, and a refused row shown with its number.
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
  const { connection } = useWorkspace();
  const { schema, name } = relation;
  // A column the database fills itself takes no value.
  const columns = useMemo(
    () =>
      relation.columns.filter((c) => !c.generated && c.identity !== "always").map((c) => c.name),
    [relation],
  );
  const [chosen, setChosen] = useState<Chosen | null>(null);
  const [layout, setLayout] = useState<Layout | null>(null);
  const [mapping, setMapping] = useState<Mapping>([]);
  const [emptyIsNull, setEmptyIsNull] = useState(true);
  const [progress, setProgress] = useState<Progress>({ bytes: 0, rows: 0 });
  const stop = useRef<AbortController | null>(null);
  const outcome = useRef<HTMLDivElement>(null);

  const found = useMemo(() => (chosen && layout ? read(chosen, layout) : {}), [chosen, layout]);
  const lay = (file: Chosen, next: Layout) => {
    setLayout(next);
    setMapping(autoMap(read(file, next).sample?.sources ?? [], columns, next));
  };

  const pick = useMutation({
    mutationFn: async (file: File): Promise<Chosen> => ({
      file,
      text: await head(file, SAMPLE_BYTES),
      whole: file.size <= SAMPLE_BYTES,
    }),
    onSuccess: (file) => {
      setChosen(file);
      lay(file, sniff(file.text));
    },
  });

  const run = useMutation({
    mutationFn: (job: { chosen: Chosen; layout: Layout; sources: string[] }) => {
      stop.current = new AbortController();
      setProgress({ bytes: 0, rows: 0 });
      return runImport(
        {
          connectionId: connection.id,
          schema,
          name,
          file: job.chosen.file,
          layout: job.layout,
          sources: job.sources,
          mapping,
          emptyIsNull,
        },
        stop.current.signal,
        setProgress,
      );
    },
    onSuccess: (rows) => {
      notify(`Imported ${formatCount(rows)} ${rows === 1n ? "row" : "rows"}`);
      onImported();
      close();
    },
  });

  const close = () => {
    stop.current?.abort();
    setChosen(null);
    setLayout(null);
    setMapping([]);
    pick.reset();
    run.reset();
    onClose();
  };

  // How far the import is, and what refused it, are drawn under the steps: they are brought into sight.
  const { isPending: running, isError: failed } = run;
  useEffect(() => {
    if (running || failed) {
      outcome.current?.scrollIntoView({ block: "nearest" });
    }
  }, [running, failed]);

  const problem = mappingProblem(mapping);
  const ready = chosen && layout && found.sample && found.sample.rows.length > 0 && problem === "";
  const cancelled = run.isError && stop.current?.signal.aborted;
  const preview = found.sample?.rows.slice(0, PREVIEW_ROWS) ?? [];
  const mapped = mappedColumns(mapping);
  const confirmed = useConfirmedWrite();
  const start = () => {
    if (chosen && layout && found.sample) {
      const job = { chosen, layout, sources: found.sample.sources };
      const rows = chosen.whole ? `${countOf(found.sample.rows.length, "row")} of` : "the rows of";
      confirmed({
        title: `Import into ${schema}.${name}`,
        confirmLabel: "Import",
        lead: `This inserts ${rows} ${chosen.file.name} into ${schema}.${name}. Nothing is kept until the last row is.`,
        run: () => run.mutate(job),
      });
    }
  };

  // A file read whole is counted in rows, which says how far the database is; a longer one in the bytes read.
  const every = chosen?.whole ? (found.sample?.rows.length ?? 0) : 0;
  // The row the database refused, where the file's start holds it.
  const refusedAt = run.isError && !cancelled ? Number(queryErrorOf(run.error)?.row ?? 0n) : 0;
  const refused = refusedAt > 0 ? found.sample?.rows[refusedAt - 1] : undefined;
  const cellsOf = (row: Sample["rows"][number]) =>
    layout ? toCells(row, mapping, layout, emptyIsNull) : [];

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
          <FileField
            key={String(open)}
            disabled={run.isPending}
            onFile={(file) => {
              run.reset();
              if (file) {
                pick.mutate(file);
              } else {
                pick.reset();
                setChosen(null);
                setLayout(null);
              }
            }}
          />
          {pick.error && <ErrorCallout title="The file was not read" error={pick.error} />}
          {found.error !== undefined && (
            <ErrorCallout title="The file was not understood" error={found.error} />
          )}
          {chosen && layout && (
            <LayoutFields
              layout={layout}
              emptyIsNull={emptyIsNull}
              disabled={run.isPending}
              onLayout={(next) => lay(chosen, next)}
              onEmptyIsNull={setEmptyIsNull}
            />
          )}
        </Step>

        {chosen && layout && found.sample && (
          <>
            <Step
              n={2}
              title="Match the columns"
              note={`${chosen.file.name}, ${formatBytes(chosen.file.size)}`}
            >
              <p className="form-note text-quiet">
                Each column of the file, with its first value, and the table column it goes to.
                Table columns that receive nothing take their defaults.
              </p>
              <div className="import-columns">
                {mapping.map((m, i) => (
                  <wa-select
                    key={m.source}
                    label={m.source}
                    hint={firstValue(found.sample?.rows[0]?.[i] ?? null)}
                    size="s"
                    value={m.column === null ? LEFT_OUT : String(columns.indexOf(m.column))}
                    disabled={run.isPending}
                    onInput={(e) => {
                      const value = String((e.target as WaSelect).value);
                      const column = value === LEFT_OUT ? null : (columns[Number(value)] ?? null);
                      setMapping(mapping.map((old, n) => (n === i ? { ...old, column } : old)));
                    }}
                  >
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
              {found.sample.rows.length === 0 ? (
                <p className="import-problem">The file holds no rows.</p>
              ) : problem !== "" ? (
                <p className="import-problem">{problem}</p>
              ) : (
                <RowsTable
                  caption={previewCaption(preview.length)}
                  columns={mapped}
                  rows={preview.map(cellsOf)}
                />
              )}
            </Step>
          </>
        )}

        <div ref={outcome} className="import-outcome">
          {run.isPending && chosen && (
            <ImportProgress file={chosen.file} every={every} progress={progress} />
          )}
          {run.isError && !cancelled && (
            <>
              <ErrorCallout title="Nothing was imported" error={run.error} onRetry={start} />
              {refused && (
                <RowsTable
                  className="import-refused"
                  caption={`Row ${formatCount(refusedAt)} of the file, which was refused.`}
                  columns={mapped}
                  rows={[cellsOf(refused)]}
                />
              )}
            </>
          )}
        </div>
      </div>
      <wa-button slot="footer" appearance="plain" onClick={close}>
        {run.isPending ? "Cancel the import" : "Cancel"}
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        disabled={!ready}
        loading={run.isPending}
        onClick={start}
      >
        <span slot="start">
          <FontAwesomeIcon icon={faFileImport} />
        </span>
        Import
      </wa-button>
    </wa-dialog>
  );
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
