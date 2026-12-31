import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useId, useRef, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { notify } from "~/components/toast";
import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import type { SnapshotContents } from "~/gen/dbselect/v1/schema_compare_pb";
import { client } from "~/lib/api";
import { own } from "~/lib/events";
import { fileNameOf } from "~/lib/download";
import { countUsage } from "~/lib/reporting";
import { catalogQuery } from "~/lib/session";
import { countOf } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { closeToolDialog, type Snapped } from "./open";
import { SavePath } from "./parts";

const NOTHING: Snapped = { schema: "" };

const close = () => closeToolDialog("snapshot");

/** SnapshotDialog saves a schema's structure to a file that a compare reads, and says first what the file holds. */
export function SnapshotDialog({
  open,
  round,
  snapped,
}: {
  open: boolean;
  /** round counts the openings: each reads the schema again. */
  round: number;
  /** snapped is what the dialog was opened on; it keeps the last through its closing. */
  snapped?: Snapped;
}) {
  const [last, setLast] = useState(snapped ?? NOTHING);
  if (snapped && snapped !== last) {
    setLast(snapped);
  }
  const [writing, setWriting] = useState(false);
  const saved = useRef(false);
  return (
    <wa-dialog
      className="tool-dialog"
      label={last.choice ? "Save a schema snapshot" : `Save a snapshot of ${last.schema}`}
      open={open}
      light-dismiss={!writing}
      onwa-hide={own((event) => {
        if (writing && open) {
          event.preventDefault();
        }
      })}
      onwa-after-hide={own(() => {
        close();
        // What goes on may ask in a dialog of its own, so this one has gone first.
        if (saved.current) {
          saved.current = false;
          last.onSaved?.();
        }
      })}
    >
      {round > 0 && (
        <Form
          key={round}
          snapped={last}
          open={open}
          onWriting={setWriting}
          onSaved={() => {
            saved.current = true;
            close();
          }}
        />
      )}
    </wa-dialog>
  );
}

function Form({
  snapped,
  open,
  onWriting,
  onSaved,
}: {
  snapped: Snapped;
  open: boolean;
  onWriting: (writing: boolean) => void;
  onSaved: () => void;
}) {
  const { connection } = useWorkspace();
  const connectionId = snapped.connectionId ?? connection.id;
  const [schema, setSchema] = useState(snapped.schema);
  const [{ path, chosen }, setFile] = useState({ path: "", chosen: "" });
  const catalog = useQuery({ ...catalogQuery(connectionId, false), enabled: snapped.choice });
  const schemas = catalog.data?.schemas.map((s) => s.name) ?? [schema];
  const read = useQuery({
    queryKey: ["snapshot", connectionId, schema],
    queryFn: ({ signal }) =>
      client.saveSchemaSnapshot({ connectionId, schema, validateOnly: true }, { signal }),
    enabled: open,
    gcTime: 0,
    staleTime: Infinity,
  });
  const contents = read.data?.contents;
  const chips = contents && written(contents);
  const save = useMutation({
    mutationFn: () => {
      onWriting(true);
      return client.saveSchemaSnapshot({
        connectionId,
        schema,
        path: path.trim(),
        // Only a file the OS's own dialog asked about is replaced.
        overwrite: path === chosen,
      });
    },
    onSuccess: (saved) => {
      const name = saved.path.split(/[\\/]/).pop() ?? saved.path;
      countUsage(Feature.EXPORTS);
      notify(
        saved.unchanged
          ? `${name} already holds this structure. The file was left as it is.`
          : `Saved a snapshot of ${schema} to ${name}`,
      );
      onSaved();
    },
    onSettled: () => onWriting(false),
  });
  const empty = chips?.length === 0;
  const ready = chips !== undefined && !empty && path.trim() !== "";
  return (
    <>
      <form
        className="tool-form"
        onSubmit={(e) => {
          e.preventDefault();
        }}
      >
        <p className="form-note">
          The structure of one schema, in a file, to compare with later. It holds no rows, no host,
          and no login, and it is not a backup.
        </p>
        {snapped.choice && (
          <wa-select
            label="Schema"
            className="mono-value"
            disabled={save.isPending}
            value={String(schemas.indexOf(schema))}
            onInput={(e) => {
              const next = schemas[Number((e.target as WaSelect).value)];
              if (next !== undefined) {
                setSchema(next);
                save.reset();
              }
            }}
          >
            {schemas.map((s, i) => (
              <wa-option key={s} value={String(i)}>
                {s}
              </wa-option>
            ))}
          </wa-select>
        )}
        {read.error ? (
          <ErrorCallout
            title="The schema could not be read"
            error={read.error}
            onRetry={() => void read.refetch()}
            retrying={read.isFetching}
          />
        ) : !contents || !chips ? (
          <Busy>Reading {schema}…</Busy>
        ) : empty ? (
          <EmptyState icon={faTable} title="Nothing to save">
            {schema} has no table, view, sequence, or routine.
          </EmptyState>
        ) : (
          <>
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
            <NotIn contents={contents} />
            <wa-callout variant="warning">
              <span slot="icon">
                <FontAwesomeIcon icon={faTriangleExclamation} />
              </span>
              The file holds SQL text from the schema: defaults, view queries, triggers, routines,
              and comments. Read it for a secret before it goes to Git.
            </wa-callout>
          </>
        )}
        {!empty && (
          <SavePath
            kind="snapshot"
            named={`${fileNameOf(schema, "schema")}.schema.json`}
            extension=".json"
            value={path}
            first
            onChange={(change) => {
              setFile((now) => ({ ...now, ...change }));
              save.reset();
            }}
          />
        )}
        {save.error && (
          <ErrorCallout title="The snapshot was not saved" error={save.error}>
            Nothing was kept: a file that is not written whole is deleted.
          </ErrorCallout>
        )}
      </form>
      <wa-button slot="footer" appearance="plain" disabled={save.isPending} onClick={close}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        disabled={!ready}
        loading={save.isPending}
        onClick={() => save.mutate()}
      >
        Save snapshot
      </wa-button>
    </>
  );
}

/** written counts what the file holds, each kind it has. */
function written(contents: SnapshotContents): string[] {
  const kinds: [number, string, string?][] = [
    [contents.tables, "table"],
    [contents.views, "view"],
    [contents.keys, "key"],
    [contents.indexes, "index", "indexes"],
    [contents.triggers, "trigger"],
    [contents.sequences, "sequence"],
    [contents.enums, "enum type"],
    [contents.routines, "routine"],
  ];
  return kinds.filter(([n]) => n > 0).map(([n, one, many]) => countOf(n, one, many));
}

/** NotIn names what no snapshot of the engine holds, and what of this schema the login could not read. */
function NotIn({ contents }: { contents: SnapshotContents }) {
  const [open, setOpen] = useState(false);
  const names = useId();
  const { leavesOut, unread } = contents;
  return (
    <div className="wa-stack wa-gap-2xs">
      <span className="eyebrow">Not in this snapshot</span>
      <p className="form-note">{sentence(leavesOut)}</p>
      {unread.length > 0 && (
        <div>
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
            {countOf(unread.length, "thing")} this login cannot read
          </wa-button>
          {open && (
            <ul id={names} className="dbml-left dbml-names mono enter">
              {unread.map((gap, i) => (
                <li key={i}>
                  {gap.kind} {gap.name}
                  {gap.part && `: its ${gap.part}`}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}

/** sentence joins kinds that hold commas of their own. */
function sentence(kinds: string[]): string {
  const text = kinds.join("; ");
  return text === "" ? "" : `${text.charAt(0).toUpperCase()}${text.slice(1)}.`;
}
