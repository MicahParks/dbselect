import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import { faFileLines } from "@fortawesome/sharp-solid-svg-icons/faFileLines";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";

import { DRAW_ALL, layout, listed, type Layout } from "~/diagram/layout";
import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import { SchemaDocumentFormat } from "~/gen/dbselect/v1/schema_document_pb";
import { client } from "~/lib/api";
import { autofocus } from "~/lib/autofocus";
import { countUsage } from "~/lib/reporting";
import { catalogQuery } from "~/lib/session";
import { countOf, formatBytes, formatCount, listOf } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import {
  documentFormats,
  documentName,
  holdsOf,
  partsOf,
  requestOf,
  waitsFor,
  type Documented,
  type Options,
  type Part,
  type Scope,
} from "./document";
import { running } from "./lifecycle";
import { reformatted, type Table } from "./model";
import { closeToolDialog } from "./open";
import { PickMany, SavePath } from "./parts";
import { useDocumentRun, type DocumentRun } from "./run";
import { Going, Outcome } from "./run-view";
import { FormatField, RunFooter, ToolDialog } from "./tool-dialog";

const close = () => closeToolDialog("document");

const NOTHING: Documented = { schema: "" };

const notes: Record<string, string> = {
  html: "One page with a search, the diagram to click, and a section for each table. It opens offline and prints to PDF from any browser.",
  markdown: "One file for git or a wiki, with the diagram as a Mermaid block.",
};

/**
 * DocumentDialog writes schemas' documentation to a file on the machine dbSelect runs on: their structure, as one
 * HTML page or as Markdown.
 */
export function DocumentDialog({
  open,
  round,
  documented,
}: {
  open: boolean;
  /** round counts the openings: each starts the form afresh. */
  round: number;
  /** documented is what the dialog was opened on; it keeps the last through its closing. */
  documented?: Documented;
}) {
  const documenting = useDocumentRun(round);
  const [last, setLast] = useState(documented ?? NOTHING);
  if (documented && documented !== last) {
    setLast(documented);
  }
  return (
    <ToolDialog
      open={open}
      label={`Document ${last.schema}`}
      busy={running(documenting.run)}
      onClose={close}
    >
      {round > 0 && <Form key={round} documented={last} documenting={documenting} />}
    </ToolDialog>
  );
}

/** drawn is each schema's diagram as the window places it, which the binary draws. */
async function drawn(connectionId: string, parts: Part[]) {
  const layouts = new Map<string, Layout>();
  for (const { schema, relations } of parts) {
    const { diagram } = await client.getSchemaDiagram({ connectionId, schema });
    const named = new Set(relations);
    const kept = (diagram?.tables ?? []).filter((t) => named.size === 0 || named.has(t.name));
    if (kept.length <= DRAW_ALL) {
      const names = new Set(kept.map((t) => t.name));
      const keys = (diagram?.foreignKeys ?? []).filter((k) => names.has(k.table));
      layouts.set(schema, layout(listed(kept, keys), keys));
    }
  }
  return layouts;
}

function Form({ documented, documenting }: { documented: Documented; documenting: DocumentRun }) {
  const { connection } = useWorkspace();
  const catalog = useQuery(catalogQuery(connection.id, false));
  const { schema, table } = documented;
  const [options, setOptions] = useState<Options>(() => ({
    scope: table === undefined ? "schema" : "tables",
    schema,
    schemas: [],
    tables: table === undefined ? [] : [{ schema, name: table }],
    format: documentFormats[0],
    path: "",
    chosen: "",
  }));
  const { scope, format, path, tables } = options;
  const set = (change: Partial<Options>) => setOptions((now) => ({ ...now, ...change }));

  const listing = useMemo(() => catalog.data?.schemas ?? [], [catalog.data]);
  const names = listing.map((s) => s.name);
  const every = useMemo(
    () => listing.flatMap((s) => s.relations.map((r): Table => ({ schema: s.name, name: r.name }))),
    [listing],
  );
  const parts = partsOf(options);
  const holds = holdsOf(parts, listing);
  const scopes: [Scope, string][] = [
    ["schema", `All of ${schema}`],
    ["schemas", "Schemas"],
    ["tables", "Tables"],
  ];

  const named = documentName(connection.database, parts, format.extension);
  const { run } = documenting;
  const { done } = run;
  const going = running(run);
  const html = format.format === SchemaDocumentFormat.HTML;
  const start = () => {
    countUsage(Feature.EXPORTS);
    documenting.start(async function* (_, signal) {
      const layouts = html ? await drawn(connection.id, parts) : new Map<string, Layout>();
      signal.throwIfAborted();
      yield* client.exportSchemaDocument(requestOf(connection.id, options, layouts), { signal });
    });
  };
  const chips = [
    holds.tables > 0 && countOf(holds.tables, "table"),
    holds.views > 0 && countOf(holds.views, "view"),
    holds.sequences > 0 && countOf(holds.sequences, "sequence"),
    holds.enumTypes > 0 && countOf(holds.enumTypes, "enum type"),
  ].filter((chip) => chip !== false);

  return (
    <>
      {run.phase === "idle" ? (
        <div className="tool-form">
          <wa-radio-group
            className="tool-choice"
            label="What to document"
            orientation="horizontal"
            value={scope}
            onInput={(e) => set({ scope: (e.target as WaRadioGroup).value as Scope })}
          >
            {scopes.map(([value, label]) => (
              <wa-radio
                key={value}
                ref={value === scope ? autofocus : undefined}
                appearance="button"
                value={value}
              >
                {label}
              </wa-radio>
            ))}
          </wa-radio-group>
          {scope === "schemas" && (
            <PickMany
              label="Schemas to document"
              placeholder="Type to find a schema"
              names={names}
              picked={options.schemas.map((s) => names.indexOf(s))}
              onPick={(places) => set({ schemas: places.flatMap((i) => names[i] ?? []) })}
            />
          )}
          {scope === "tables" && (
            <PickMany
              label="Tables to document"
              placeholder="Type to find a table"
              names={every.map((t) => `${t.schema}.${t.name}`)}
              picked={tables.map((t) =>
                every.findIndex((e) => e.schema === t.schema && e.name === t.name),
              )}
              onPick={(places) => set({ tables: places.flatMap((i) => every[i] ?? []) })}
            />
          )}
          <div className="wa-stack wa-gap-2xs">
            <FormatField
              formats={documentFormats}
              value={format.id}
              onChange={(id) => {
                const next = documentFormats.find((f) => f.id === id);
                if (next) {
                  set({ format: next, path: reformatted(path, format, next) });
                }
              }}
            />
            <p className="text-quiet form-note">
              {notes[format.id]} The same schema always writes the same file, so a commit shows only
              what changed.
            </p>
          </div>
          {chips.length > 0 && (
            <div className="wa-cluster wa-gap-xs">
              {chips.map((chip) => (
                <span key={chip} className="chip">
                  {chip}
                </span>
              ))}
            </div>
          )}
          {holds.large && (
            <p className="form-note">
              {html
                ? `Over ${DRAW_ALL} tables: the diagram is drawn a table at a time, each with its neighbors.`
                : `Over ${DRAW_ALL} tables: the diagram is left out.`}
            </p>
          )}
          <wa-callout variant="neutral">
            <span slot="icon">
              <FontAwesomeIcon icon={faTriangleExclamation} />
            </span>
            <strong>Structure only, but structure can carry data.</strong> No row is read. A
            default, a check, an enum's labels, a comment, and the text of a view or a trigger are
            written exactly as the database holds them: read the file before you publish it.
            <br />
            Never in the file: the host, the login, or the connection's name.
          </wa-callout>
          <SavePath named={named} extension={format.extension} value={path} onChange={set} />
        </div>
      ) : (
        <div className="tool-run" data-busy={going ? "true" : undefined} aria-busy={going}>
          {going && (
            <Going
              label="Documenting the schema"
              value={run.total > 0 ? (100 * run.read) / run.total : undefined}
            >
              {run.phase === "cancelling"
                ? "Stopping…"
                : run.total === 0
                  ? "Reading the catalog…"
                  : run.read < run.total
                    ? `Read ${formatCount(run.read)} of ${formatCount(run.total)} tables, views, and sequences…`
                    : "Writing the file…"}
            </Going>
          )}
          <Outcome
            run={run}
            done={
              done && (
                <span>
                  <strong className="mono tool-file">{done.path}</strong> documents{" "}
                  {listOf([
                    countOf(done.tables, "table"),
                    ...(done.views > 0 ? [countOf(done.views, "view")] : []),
                  ])}
                  , {formatBytes(done.bytes)}.
                  {done.refused > 0 &&
                    ` ${countOf(done.refused, "object")} the login could not read ${done.refused === 1 ? "is" : "are"} left out: the file names ${done.refused === 1 ? "it" : "them"}.`}
                  {holds.large &&
                    (html
                      ? " The diagram is drawn a table at a time: there are too many tables for one picture."
                      : " The diagram is left out: there are too many tables for one picture.")}
                </span>
              )
            }
            kept="No file was written."
            title="The document was not written"
            error={run.error ?? new Error("The export stopped without saying how it ended.")}
            onRetry={start}
          />
        </div>
      )}
      <RunFooter
        noun="document"
        tool={documenting}
        action="Document"
        icon={faFileLines}
        why={catalog.isPending ? "Reading the catalog…" : waitsFor(options, holds)}
        onStart={start}
        onClose={close}
      />
    </>
  );
}
