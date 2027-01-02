import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faDiagramNext } from "@fortawesome/sharp-solid-svg-icons/faDiagramNext";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { Code, ConnectError } from "@connectrpc/connect";
import { useMutation } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import type { DependentRows } from "~/gen/dbselect/v1/result_pb";
import { client, queryClient, queryErrorOf, stoppedTitle, unchangedTitle } from "~/lib/api";
import { can, speaksSql } from "~/lib/engine";
import { relationQuery } from "~/lib/session";
import { countOf, formatCount } from "~/lib/text";
import { useConfirmedWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { ChangesBar } from "./changes-bar";
import {
  commitRequest,
  movedKey,
  pendingCount,
  pendingSteps,
  type PendingChanges,
  undoneIds,
} from "./pending";
import { committedLabel, timeOf, useCommitted } from "./committed";
import { LeftRows } from "./left-rows";
import { applyEach, changesLabel, Refused, tableId } from "./store";

function parts(changes: PendingChanges): string {
  const kinds: [number, string, string][] = [
    [changes.updates.size, "row edited", "rows edited"],
    [changes.inserts.length, "new row", "new rows"],
    [changes.deletes.size, "row deleted", "rows deleted"],
  ];
  return kinds
    .filter(([n]) => n > 0)
    .map(([n, one, many]) => `${formatCount(n)} ${n === 1 ? one : many}`)
    .join(" · ");
}

/** PendingBar is a table's pending changes: their count, the SQL a commit runs, Discard, and Commit. */
export function PendingBar(props: {
  schema: string;
  name: string;
  changes: PendingChanges;
  /** rowKey is the table's now: with one, its commits are said in a strip that offers their undo. */
  rowKey: readonly string[];
  onCommitted: () => void;
}) {
  return pendingCount(props.changes) === 0 ? null : <Bar {...props} />;
}

function Bar({
  schema,
  name,
  changes,
  rowKey,
  onCommitted,
}: {
  schema: string;
  name: string;
  changes: PendingChanges;
  rowKey: readonly string[];
  onCommitted: () => void;
}) {
  const { connection, committed, pending } = useWorkspace();
  const table = tableId(schema, name);
  const { staged } = useCommitted(committed, table);
  const undone = undoneIds(changes);
  const count = pendingCount(changes);
  const together = !connection.oneChangeACommit;
  const undoes = can(connection, Capability.DATA_COMPARE);
  const request = useMemo(
    () => ({ connectionId: connection.id, schema, name, ...commitRequest(changes) }),
    [connection.id, schema, name, changes],
  );
  const [dependents, setDependents] = useState<DependentRows[] | null>(null);
  const confirmed = useConfirmedWrite();

  const commit = useMutation({
    mutationFn: (cascade: boolean) =>
      pending.send(table, changes, async () => {
        const sent = { parts: parts(changes), undone };
        if (together || cascade) {
          const resp = await client.commitChanges({ ...request, cascade });
          pending.committed(table, changes);
          const { rowsAffected, dependents, undo } = resp;
          return { ...sent, committed: count, rows: rowsAffected, dependents, undo };
        }
        const committed = await applyEach(
          pendingSteps(changes),
          (step) =>
            client.commitChanges({ connectionId: connection.id, schema, name, ...step.request }),
          (step) => pending.settle(table, step),
        );
        return {
          ...sent,
          committed,
          rows: BigInt(committed),
          dependents: [] as DependentRows[],
          undo: undefined,
        };
      }),
    onSuccess: ({ committed: n, rows, dependents, undo, parts, undone }) => {
      const tables = dependents.filter((d) => d.rowCount > 0n).length;
      const reached = tables > 1 ? `: ${formatCount(rows)} rows across ${tables} tables` : "";
      if (undo && rowKey.length > 0) {
        const commit = { at: new Date(), count: n, parts, rows: reached };
        committed.add(table, undo, commit, undone);
      } else {
        notify(committedLabel(n) + reached);
      }
      onCommitted();
    },
    onError: (error) => {
      if (error instanceof Refused && error.applied > 0) {
        onCommitted();
      }
      const cause = error instanceof Refused ? error.error : error;
      if (ConnectError.from(cause).code === Code.FailedPrecondition) {
        // The table's key may be another now, which what is pending is then refused by.
        void queryClient.invalidateQueries(relationQuery(connection.id, schema, name));
      }
    },
  });
  const preview = useMutation({
    mutationFn: () =>
      client.previewDelete({
        connectionId: connection.id,
        schema,
        name,
        keys: request.deletes,
      }),
    onSuccess: (resp) => {
      commit.reset();
      setDependents(resp.dependents);
    },
  });

  const resetCommit = commit.reset;
  const resetPreview = preview.reset;
  useEffect(() => {
    // A change made after a refusal answers it. What settles during a commit is the commit's own.
    if (!commit.isPending) {
      resetCommit();
      resetPreview();
      setDependents(null);
    }
  }, [changes, resetCommit, resetPreview]);

  const moved = movedKey(changes, rowKey);
  const blocked =
    moved &&
    `These changes find their rows by ${moved.join(", ")}, and ${
      rowKey.length === 0
        ? "the table has no key now"
        : `the table's key is now ${rowKey.join(", ")}`
    }.`;
  const blockedByKey =
    can(connection, Capability.CASCADE_DELETE) &&
    request.deletes.length > 0 &&
    request.undoes.length === 0 &&
    queryErrorOf(commit.error)?.referenced === true;
  const dependentTotal = dependents?.reduce((sum, d) => sum + Number(d.rowCount), 0) ?? 0;
  const refused = commit.error instanceof Refused ? commit.error : null;

  return (
    <ChangesBar
      name="Pending changes"
      language={speaksSql(connection.engine) ? "SQL" : "Commands"}
      count={count}
      parts={parts(changes)}
      lost={
        <>
          The edits, new rows, and deletions of{" "}
          <span className="mono">
            {schema}.{name}
          </span>{" "}
          that are not committed will be lost. The database is not changed.
        </>
      }
      plan={{
        key: request,
        statements: async (signal) =>
          (await client.commitChanges({ ...request, validateOnly: true }, { signal })).statements,
      }}
      action={{
        label: "Commit",
        hint: together
          ? "Commit in one transaction (Ctrl+S)"
          : "Commit one change at a time: this database holds no transaction (Ctrl+S)",
        busy: commit.isPending,
        blocked,
        run: () => commit.mutate(false),
      }}
      onDiscard={() => pending.discard(table)}
    >
      {staged && undone.has(staged.undoId) && (
        <>
          <p className="changes-note">
            {staged.count === staged.of
              ? `These undo the commit of ${timeOf(staged.at)}. `
              : `These undo ${formatCount(staged.count)} of the ${countOf(staged.of, "change")} committed at ${timeOf(staged.at)}. `}
            Nothing is written until you commit them. Discard leaves the table as it is.
          </p>
          <LeftRows left={staged.left} />
        </>
      )}
      {blocked && (
        <p className="changes-note" role="alert">
          {blocked} They are not committed, since they might reach other rows. Discard them, and
          make them again on the rows as they are.
        </p>
      )}
      {!together && (
        <p className="changes-note">
          This database holds no transaction, so each change is committed alone as it is sent. A
          refused one leaves those before it committed.
        </p>
      )}
      {refused ? (
        <ErrorCallout
          title={stoppedTitle(
            refused.error,
            `${refused.applied} of ${refused.of} changes were committed and stay`,
          )}
          error={refused.error}
        />
      ) : (
        commit.error &&
        !dependents && (
          <ErrorCallout title={unchangedTitle(commit.error)} error={commit.error}>
            {blockedByKey && (
              <>
                <p className="changes-next">
                  Other rows reference the deleted ones through a foreign key. The dependent rows
                  can be deleted first, in the same transaction, once you have seen how many there
                  are.
                </p>
                <wa-button
                  size="s"
                  appearance="outlined"
                  loading={preview.isPending}
                  onClick={() => preview.mutate()}
                >
                  <span slot="start">
                    <FontAwesomeIcon icon={faDiagramNext} />
                  </span>
                  Show what depends on these rows
                </wa-button>
              </>
            )}
          </ErrorCallout>
        )
      )}
      {blockedByKey && !dependents && preview.error && (
        <ErrorCallout
          title="The dependent rows could not be counted"
          error={preview.error}
          onRetry={() => preview.mutate()}
          retrying={preview.isPending}
        />
      )}
      {dependents && (
        <div className="cascade enter">
          <div className="section-head">
            <h3 className="eyebrow">What the delete reaches</h3>
            <span className="chip chip-danger">
              {formatCount(dependentTotal)} {dependentTotal === 1 ? "row" : "rows"}
            </span>
          </div>
          <div className="data-table-scroll">
            <table className="data-table">
              <thead>
                <tr>
                  <th>Table</th>
                  <th>Reached through</th>
                  <th>On delete</th>
                  <th className="data-table-num">Rows</th>
                </tr>
              </thead>
              <tbody>
                {dependents.map((d, i) => (
                  <tr key={i}>
                    <td className="mono">
                      {d.schema}.{d.name}
                    </td>
                    <td className="mono">{d.constraint || "deleted rows"}</td>
                    <td>{d.onDelete}</td>
                    <td className="data-table-num mono">{formatCount(d.rowCount)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p className="changes-note">
            Counts follow foreign keys only; triggers may add to what actually changes. A key that
            sets NULL or a default on delete is left to the database: its rows stay. Everything runs
            in one transaction, deepest tables first, and is rolled back if any table loses a
            different number of rows.
            {undoes &&
              " Undo commit can’t bring the dependent rows back: dbSelect never reads them."}
          </p>
          {commit.error && (
            <ErrorCallout title={unchangedTitle(commit.error)} error={commit.error} />
          )}
          <div className="form-actions">
            <wa-button
              size="s"
              variant="danger"
              loading={commit.isPending}
              onClick={() =>
                confirmed({
                  title: `Commit, deleting ${countOf(dependentTotal, "dependent row")}`,
                  confirmLabel: "Commit and delete",
                  lead: `This commits ${changesLabel(count)} to ${schema}.${name} and, in the same transaction, first deletes the rows that reference the deleted ones:`,
                  warning: (
                    <>
                      <ul className="danger-facts" aria-label="What the delete reaches">
                        {dependents
                          .filter((d) => d.rowCount > 0n)
                          .map((d, i) => (
                            <li key={i} className="chip chip-danger chip-name">
                              {countOf(Number(d.rowCount), "row")} of {d.schema}.{d.name}
                            </li>
                          ))}
                      </ul>
                      {undoes && (
                        <p className="changes-note">Undo commit can’t bring these rows back.</p>
                      )}
                    </>
                  ),
                  run: () => commit.mutate(true),
                })
              }
            >
              <span slot="start">
                <FontAwesomeIcon icon={faTrash} />
              </span>
              Commit, deleting all {formatCount(dependentTotal)} rows
            </wa-button>
            <wa-button
              size="s"
              appearance="plain"
              disabled={commit.isPending}
              onClick={() => setDependents(null)}
            >
              Not now
            </wa-button>
          </div>
        </div>
      )}
    </ChangesBar>
  );
}
