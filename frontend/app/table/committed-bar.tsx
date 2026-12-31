import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faArrowRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateLeft";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { type RefObject, useId, useRef } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { notify } from "~/components/toast";
import { client, errorMessage } from "~/lib/api";
import { countOf, formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { type Committed, committedLabel, timeOf, useCommitted } from "./committed";
import { LeftRows } from "./left-rows";
import { type Key, pendingCount } from "./pending";
import { tableId } from "./store";

/** named is how many rows a sentence names before it counts the rest. */
const named = 3;

/** useUndoCommit stages the opposite of a table's earlier commit as pending changes, which writes nothing. */
export function useUndoCommit(
  schema: string,
  name: string,
  rowKey: string[],
  panel: RefObject<HTMLElement | null>,
) {
  const { connection, committed, pending } = useWorkspace();
  const table = tableId(schema, name);
  const { undoable, last } = useCommitted(committed, table);
  const label = (key: Key) =>
    key.cells.map((c, i) => `${rowKey[i] ?? ""} = ${c.isNull ? "NULL" : c.text}`).join(", ");

  /** inStrip is whether the strip shows this commit, and so says itself what came of its undo. */
  const inStrip = (undoId: string) =>
    pendingCount(pending.changes(table)) === 0 && committed.last(table)?.undoId === undoId;

  const running = useRef<AbortController>(null);
  const stage = useMutation({
    mutationFn: async (commit: Committed) => {
      running.current = new AbortController();
      const resp = await client.stageUndo(
        { connectionId: connection.id, undoId: commit.undoId },
        { signal: running.current.signal },
      );
      const waiting = pending.stageUndo(table, commit.undoId, resp.rows);
      const left = [
        ...resp.left.map(({ label, why }) => ({ label, why })),
        ...waiting.map((key) => ({ label: label(key), why: "has a pending change" })),
      ];
      return { left, count: resp.rows.length - waiting.length };
    },
    onSuccess: ({ left, count }, { undoId, at }) => {
      if (count === 0) {
        if (!inStrip(undoId)) {
          notify(
            "Nothing was staged: every row was changed after the commit, or has a pending change",
            "danger",
            6000,
          );
        }
        return;
      }
      committed.stage(table, { undoId, at, count, of: count + left.length, left });
      // The review is what comes next, and never the commit: Enter there writes nothing.
      requestAnimationFrame(() =>
        panel.current?.querySelector<HTMLElement>(".changes-statements")?.focus(),
      );
    },
    onError: (error, { undoId }) => {
      if (!inStrip(undoId) && !running.current?.signal.aborted) {
        notify(`Nothing was staged: ${errorMessage(error)}`, "danger", 6000);
      }
    },
  });
  return {
    undoable,
    last,
    stage,
    cancel: () => {
      running.current?.abort();
      stage.reset();
    },
    dismiss: () => {
      stage.reset();
      committed.dismiss(table);
      panel.current?.querySelector<HTMLElement>("wa-data-grid")?.focus();
    },
  };
}

/** CommittedBar says what the table's last commit was, and offers its undo, until it is dismissed. */
export function CommittedBar({ undo }: { undo: ReturnType<typeof useUndoCommit> }) {
  const id = useId();
  const { last, stage } = undo;
  if (!last) {
    return null;
  }
  const busy = stage.isPending;
  const mine = stage.variables?.undoId === last.undoId;
  const refused = mine && stage.data?.count === 0 ? stage.data.left : null;
  const failed = mine ? stage.error : null;
  const covered = last.count - last.missing.length;
  const others = last.missing.length - named;
  const body =
    busy ||
    refused ||
    failed ||
    last.why ||
    last.missing.length > 0 ||
    last.triggers ||
    last.dropped > 0;

  return (
    <section
      className="changes-bar changes-bar-done"
      aria-label="Last commit"
      data-busy={busy}
      aria-busy={busy}
    >
      <div className="changes-strip">
        <strong className="changes-count" role="status">
          {committedLabel(last.count) + last.rows}
        </strong>
        <span className="changes-parts">
          {last.parts} · {timeOf(last.at)}
        </span>
        {last.undoId !== "" && (
          <span className="changes-note changes-kept">Undo is kept until you disconnect.</span>
        )}
        {last.undoId !== "" && last.missing.length > 0 && (
          <span className="chip">
            Undo covers {formatCount(covered)} of {formatCount(last.count)}
          </span>
        )}
        <span className="changes-space"></span>
        {last.undoId !== "" && (
          <>
            <wa-button
              id={`${id}-undo`}
              size="s"
              appearance="outlined"
              loading={busy}
              disabled={refused !== null}
              onClick={() => stage.mutate(last)}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faArrowRotateLeft} />
              </span>
              Undo commit
            </wa-button>
            <wa-tooltip for={`${id}-undo`}>
              {refused
                ? "Every row of this commit was changed after it"
                : "Stage the opposite changes for review. Nothing is written until you commit them."}
            </wa-tooltip>
          </>
        )}
        <wa-button
          id={`${id}-dismiss`}
          size="s"
          appearance="plain"
          disabled={busy}
          onClick={undo.dismiss}
        >
          <FontAwesomeIcon icon={faXmark} />
          <span className="wa-visually-hidden">Dismiss</span>
        </wa-button>
        <wa-tooltip for={`${id}-dismiss`}>Dismiss</wa-tooltip>
      </div>
      {body && (
        <div className="changes-body">
          {busy && (
            <div className="changes-reading">
              <Busy>Reading {countOf(covered, "row")} as they are now…</Busy>
              <wa-button size="s" appearance="plain" onClick={undo.cancel}>
                Cancel
              </wa-button>
            </div>
          )}
          {failed && (
            <ErrorCallout
              title="Nothing was staged: the rows could not be read"
              error={failed}
              onRetry={() => stage.mutate(last)}
              retrying={busy}
            />
          )}
          {refused && (
            <>
              <strong role="status">Nothing was staged</strong>
              <LeftRows left={refused} />
            </>
          )}
          {last.why && <p className="changes-note">{last.why}</p>}
          {!refused &&
            last.missing.slice(0, named).map((r, i) => (
              <p key={i} className="changes-note">
                Can’t be put back: <span className="mono">{r.label}</span> {r.why}.
              </p>
            ))}
          {!refused && others > 0 && (
            <p className="changes-note">And {formatCount(others)} more can’t be put back.</p>
          )}
          {last.triggers && last.undoId !== "" && (
            <p className="changes-note">
              A trigger may have changed more than dbSelect saw. Undo puts back only what the grid
              committed.
            </p>
          )}
          {last.dropped > 0 && (
            <p className="changes-note">
              {countOf(last.dropped, "earlier commit")} can no longer be undone: their old values
              were let go to hold this one’s.
            </p>
          )}
        </div>
      )}
    </section>
  );
}
