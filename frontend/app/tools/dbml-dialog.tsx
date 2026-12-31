import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { useId, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { copyMade, notExported } from "~/components/export-dropdown";
import { Busy, EmptyState } from "~/components/feedback";
import { dbmlFileName, dbmlSaid, leftOutOf, readDbml, withoutComment } from "~/diagram/dbml";
import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import type { DbmlLeftOut, DbmlReport } from "~/gen/dbselect/v1/diagram_pb";
import { autofocus } from "~/lib/autofocus";
import { downloadFile } from "~/lib/download";
import { engineName } from "~/lib/engine";
import { own } from "~/lib/events";
import { countUsage } from "~/lib/reporting";
import { countOf, formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { closeToolDialog } from "./open";

/** DbmlDialog writes a whole schema as DBML, and says first what of it DBML cannot. */
export function DbmlDialog({
  open,
  round,
  schema,
}: {
  open: boolean;
  /** round counts the openings: each reads the schema again. */
  round: number;
  /** schema is what the dialog was opened on; it keeps the last through its closing. */
  schema?: string;
}) {
  const [last, setLast] = useState(schema ?? "");
  if (schema !== undefined && schema !== last) {
    setLast(schema);
  }
  return (
    <wa-dialog
      className="tool-dialog"
      label={`Export ${last} as DBML`}
      open={open}
      light-dismiss
      onwa-after-hide={own(() => closeToolDialog("dbml"))}
    >
      {round > 0 && <Form key={round} schema={last} open={open} />}
    </wa-dialog>
  );
}

const close = () => closeToolDialog("dbml");

function Form({ schema, open }: { schema: string; open: boolean }) {
  const { connection } = useWorkspace();
  const [listed, setListed] = useState(true);
  const read = useQuery({
    queryKey: ["dbml", connection.id, schema],
    queryFn: () => readDbml(connection.id, schema),
    enabled: open,
    gcTime: 0,
    staleTime: Infinity,
  });
  const written = read.data;
  const report = written?.dbml;
  const text = written && (listed ? written.text : withoutComment(written));
  const file = dbmlFileName(schema);
  const empty = report?.tables === 0;
  const copy = async () => {
    try {
      countUsage(Feature.EXPORTS);
      await copyMade("text/plain", Promise.resolve(new Blob([text!], { type: "text/plain" })));
      dbmlSaid(report, "Copied", `Copied ${schema} as DBML`, listed);
      close();
    } catch (error) {
      notExported("schema", error);
    }
  };
  const save = () => {
    countUsage(Feature.EXPORTS);
    downloadFile(file, "text/plain", text!);
    dbmlSaid(report, "Saved", `Saved ${file}`, listed);
    close();
  };
  return (
    <>
      {read.error ? (
        <ErrorCallout
          title="The schema could not be read"
          error={read.error}
          onRetry={() => void read.refetch()}
          retrying={read.isFetching}
        />
      ) : !report ? (
        <Busy>Reading {schema}…</Busy>
      ) : empty ? (
        <EmptyState icon={faTable} title="No table to write">
          {schema} has no table.
        </EmptyState>
      ) : (
        <div className="tool-form">
          <Written report={report} />
          <LeftOut report={report} schema={schema} />
          {leftOutOf(report) > 0 && (
            <wa-checkbox
              checked={listed}
              onInput={(e) => setListed((e.target as WaCheckbox).checked)}
            >
              List what was left out as a comment at the top
            </wa-checkbox>
          )}
        </div>
      )}
      <wa-button slot="footer" appearance="plain" onClick={close}>
        Cancel
      </wa-button>
      {!empty && (
        <>
          <wa-button
            slot="footer"
            appearance="outlined"
            disabled={!text}
            onClick={() => void copy()}
          >
            Copy
          </wa-button>
          <wa-button
            key={text ? "ready" : "reading"}
            ref={text ? autofocus : undefined}
            slot="footer"
            variant="brand"
            disabled={!text}
            onClick={save}
          >
            Save as file…
          </wa-button>
        </>
      )}
    </>
  );
}

function Written({ report }: { report: DbmlReport }) {
  const chips = [
    countOf(report.tables, "table"),
    report.references > 0 && countOf(report.references, "reference"),
    report.enums > 0 && countOf(report.enums, "enum"),
    report.indexes > 0 && countOf(report.indexes, "index", "indexes"),
    report.notes > 0 && countOf(report.notes, "note"),
  ].filter((chip) => chip !== false);
  return (
    <div className="wa-stack wa-gap-2xs">
      <span className="eyebrow">Written</span>
      <div className="wa-cluster wa-gap-xs">
        {chips.map((chip) => (
          <span key={chip} className="chip">
            {chip}
          </span>
        ))}
      </div>
    </div>
  );
}

function LeftOut({ report, schema }: { report: DbmlReport; schema: string }) {
  const { connection } = useWorkspace();
  const left = leftOutOf(report);
  return (
    <div className="wa-stack wa-gap-2xs">
      <span className="eyebrow">DBML cannot say</span>
      {left === 0 ? (
        <p className="stage-note">DBML can say everything in {schema}.</p>
      ) : (
        <>
          <span>
            <span className="chip chip-warning">{formatCount(left)} left out</span>
          </span>
          <ul className="dbml-left">
            {report.leftOut.map((kind) => (
              <Kind key={kind.one} kind={kind} />
            ))}
          </ul>
        </>
      )}
      {report.ownTypeColumns > 0 && (
        <p className="form-note text-quiet">
          {countOf(report.ownTypeColumns, "column has a type", "columns have types")} of{" "}
          {engineName(connection.engine)}'s own (
          <span className="mono">
            {report.ownTypes.slice(0, 6).join(", ")}
            {report.ownTypes.length > 6 && ", …"}
          </span>
          ). {report.ownTypeColumns === 1 ? "It is" : "They are"} written by name; another tool may
          not know {report.ownTypeColumns === 1 ? "it" : "them"}.
        </p>
      )}
    </div>
  );
}

/** Kind is one kind of thing left out: its count, and its names once it is unfolded. */
function Kind({ kind }: { kind: DbmlLeftOut }) {
  const [open, setOpen] = useState(false);
  const names = useId();
  const count = countOf(kind.names.length, kind.one, kind.many);
  return (
    <li>
      <wa-button
        size="s"
        appearance="plain"
        aria-expanded={open}
        aria-controls={open ? names : undefined}
        onClick={() => setOpen(!open)}
      >
        <span slot="start">
          <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
        </span>
        {count}
        <span className="wa-visually-hidden">, {open ? "hide" : "show"}</span>
      </wa-button>
      {open && (
        <p id={names} className="dbml-names mono enter">
          {kind.names.join(", ")}
        </p>
      )}
    </li>
  );
}
