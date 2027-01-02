import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { refusal, stoppedBy } from "~/dependencies/model";
import { TouchedBlock } from "~/dependencies/touched-block";
import { useDependents } from "~/dependencies/use-dependents";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { DependencyKind } from "~/gen/dbselect/v1/dependency_pb";
import { client, unheard } from "~/lib/api";
import { autofocus } from "~/lib/autofocus";
import { own, typed } from "~/lib/events";
import { useWorkspace } from "~/workspace/context";
import { StageForm } from "./stage-form";
import { changesLabel } from "./store";

/** RenameDialog takes a table's new name, which is a pending change like the rest. */
export function RenameDialog({
  open,
  name,
  pending,
  onRename,
  onClose,
}: {
  open: boolean;
  name: string;
  /** pending is the new name already waiting, or empty. */
  pending: string;
  onRename: (to: string) => void;
  onClose: () => void;
}) {
  const [to, setTo] = useState("");
  const [tried, setTried] = useState(false);
  useEffect(() => {
    if (open) {
      setTo(pending || name);
      setTried(false);
    }
  }, [open, name, pending]);
  return (
    <wa-dialog label={`Rename ${name}`} open={open} light-dismiss onwa-after-hide={own(onClose)}>
      <StageForm
        label="Rename"
        onClose={onClose}
        onSubmit={() => {
          setTried(true);
          if (to.trim() !== "") {
            onRename(to.trim());
            onClose();
          }
        }}
      >
        <div className="field">
          <wa-input
            label="New name"
            className="mono-value"
            hint="The table stays in its schema. Its own name takes a pending rename back."
            ref={autofocus}
            value={to}
            onInput={(e) => setTo(typed(e))}
          ></wa-input>
          {tried && to.trim() === "" && <p className="field-error">A table needs a name.</p>}
        </div>
        <p className="stage-note">
          Nothing runs yet: the rename waits with the table's other changes until Apply, and runs
          after them. The table's tab follows it.
        </p>
      </StageForm>
    </wa-dialog>
  );
}

/** CommentDialog takes a relation's comment, a pending change like the rest; empty drops it. */
export function CommentDialog({
  open,
  name,
  comment,
  onSave,
  onClose,
}: {
  open: boolean;
  name: string;
  /** comment is the one shown: pending, else the relation's. */
  comment: string;
  onSave: (comment: string) => void;
  onClose: () => void;
}) {
  const [text, setText] = useState("");
  useEffect(() => {
    if (open) {
      setText(comment);
    }
  }, [open, comment]);
  return (
    <wa-dialog
      label={`Comment on ${name}`}
      open={open}
      light-dismiss
      onwa-after-hide={own(onClose)}
    >
      <StageForm
        label="Save comment"
        noValidate={false}
        onClose={onClose}
        onSubmit={() => {
          onSave(text);
          onClose();
        }}
      >
        <wa-textarea
          label="Comment"
          rows={4}
          resize="auto"
          hint="What the table is for, kept in the database for whoever reads it next. Empty drops the comment."
          ref={autofocus}
          value={text}
          onInput={(e) => setText(typed(e))}
        ></wa-textarea>
      </StageForm>
    </wa-dialog>
  );
}

/**
 * DropDialog drops a table once its name is typed: nothing brings a table back. It says what goes with the
 * table, counted, and what uses it, before the name can be typed.
 */
export function DropDialog({
  open,
  connectionId,
  schema,
  name,
  holds,
  pending,
  onDropped,
  onClose,
}: {
  open: boolean;
  connectionId: string;
  schema: string;
  name: string;
  /** holds counts what the table holds and so what the drop removes: its rows, its size, its indexes. */
  holds: string[];
  /** pending is how many changes wait for the table, which go with it. */
  pending: number;
  onDropped: () => void;
  onClose: () => void;
}) {
  const [entered, setEntered] = useState("");
  const drop = useMutation({
    mutationFn: () => client.dropTable({ connectionId, schema, name }),
    onSuccess: onDropped,
  });
  const reset = drop.reset;
  useEffect(() => {
    if (open) {
      setEntered("");
      reset();
    }
  }, [open, reset]);
  const changes = useMemo(() => [{ change: { case: "dropTable" as const, value: name } }], [name]);
  const touched = useDependents(schema, changes, () => "drop", open);
  const stops = stoppedBy(touched.all);
  // SQLite keeps no record of which rows a key holds: what a drop does to a key is told from the rows themselves.
  const { connection } = useWorkspace();
  const keyed = touched.all.some((t) =>
    (t.change.level?.dependencies ?? []).some(
      (d) => d.object?.kind === DependencyKind.FOREIGN_KEY && d.object.table !== name,
    ),
  );
  const readsRows = connection.engine === Engine.SQLITE && (touched.reading || keyed);
  const matches = entered === name;
  return (
    <wa-dialog
      className="danger-dialog"
      label={`Drop ${schema}.${name}`}
      open={open}
      light-dismiss={!drop.isPending}
      onwa-after-hide={own(onClose)}
    >
      <div className="stage-form" data-busy={drop.isPending}>
        <p className="danger-lead">
          <FontAwesomeIcon icon={faTriangleExclamation} />
          <span>
            {stops.length > 0
              ? `${refusal(name, stops)} If it ran, it would run at once and could not be undone.`
              : "This runs at once and cannot be undone. The table and every row in it are removed: there is no pending change to discard and no transaction to roll back."}
          </span>
        </p>
        {(holds.length > 0 || pending > 0) && (
          <ul className="danger-facts" aria-label="What goes with the table">
            {holds.map((fact) => (
              <li key={fact} className="chip chip-danger">
                {fact}
              </li>
            ))}
            {pending > 0 && <li className="chip chip-warning">{changesLabel(pending)}</li>}
          </ul>
        )}
        {readsRows && (
          <p className="stage-note">
            To say what this drop does, dbSelect reads every table with a foreign key to{" "}
            <span className="mono">{name}</span>, whole, for up to two seconds: SQLite decides by
            their rows. A table too large for that is listed under To check.
          </p>
        )}
        {touched.asked && <TouchedBlock touched={touched} subject={name} />}
        {drop.error && (
          <ErrorCallout
            title={
              unheard(drop.error)
                ? "Whether the table was dropped is not known"
                : "The table was not dropped"
            }
            error={drop.error}
          />
        )}
        <div className="drop-name">
          <wa-input
            label={`Type ${name} to drop it`}
            className="mono-value"
            autocomplete="off"
            spellcheck={false}
            disabled={touched.reading}
            value={entered}
            onInput={(e) => setEntered(typed(e))}
          ></wa-input>
        </div>
      </div>
      <wa-button
        slot="footer"
        appearance="plain"
        ref={autofocus}
        onClick={onClose}
        disabled={drop.isPending}
      >
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="danger"
        disabled={!matches}
        loading={drop.isPending}
        onClick={() => drop.mutate()}
      >
        Drop table
      </wa-button>
    </wa-dialog>
  );
}
