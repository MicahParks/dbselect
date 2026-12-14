import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faDiagramNext } from "@fortawesome/sharp-solid-svg-icons/faDiagramNext";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import type { DependentRows } from "~/gen/dbselect/v1/result_pb";
import { client, queryErrorOf } from "~/lib/api";
import { can, speaksSql } from "~/lib/engine";
import { countOf, formatCount } from "~/lib/text";
import { useConfirmedWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { ChangesBar } from "./changes-bar";
import { commitRequest, pendingCount, pendingSteps, type PendingChanges } from "./pending";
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
  onCommitted: () => void;
}) {
  return pendingCount(props.changes) === 0 ? null : <Bar {...props} />;
}

function Bar({
  schema,
  name,
  changes,
  onCommitted,
}: {
  schema: string;
  name: string;
  changes: PendingChanges;
  onCommitted: () => void;
}) {
  const { connection, pending } = useWorkspace();
  const table = tableId(schema, name);
  const count = pendingCount(changes);
  const together = !connection.oneChangeACommit;
  const request = useMemo(
    () => ({ connectionId: connection.id, schema, name, ...commitRequest(changes) }),
    [connection.id, schema, name, changes],
  );
  const [dependents, setDependents] = useState<DependentRows[] | null>(null);
  const confirmed = useConfirmedWrite();

  const commit = useMutation({
    mutationFn: async (cascade: boolean) => {
      if (together || cascade) {
        const resp = await client.commitChanges({ ...request, cascade });
        return { committed: count, rows: resp.rowsAffected, dependents: resp.dependents };
      }
      const committed = await applyEach(
        pendingSteps(changes),
        (step) =>
          client.commitChanges({ connectionId: connection.id, schema, name, ...step.request }),
        (step) => pending.settle(table, step),
      );
      return { committed, rows: BigInt(committed), dependents: [] as DependentRows[] };
    },
    onSuccess: ({ committed, rows, dependents }) => {
      const tables = dependents.filter((d) => d.rowCount > 0n).length;
      notify(
        tables > 1
          ? `Committed ${changesLabel(committed)}: ${formatCount(rows)} rows across ${tables} tables`
          : `Committed ${changesLabel(committed)}`,
      );
      pending.discard(table);
      onCommitted();
    },
    onError: (error) => {
      if (error instanceof Refused && error.applied > 0) {
        onCommitted();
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

  const blockedByKey =
    can(connection, Capability.CASCADE_DELETE) &&
    changes.deletes.size > 0 &&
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
        run: () => commit.mutate(false),
      }}
      onDiscard={() => pending.discard(table)}
    >
      {!together && (
        <p className="changes-note">
          This database holds no transaction, so each change is committed alone as it is sent. A
          refused one leaves those before it committed.
        </p>
      )}
      {refused ? (
        <ErrorCallout
          title={`${refused.applied} of ${refused.of} changes were committed and stay. The next was refused`}
          error={refused.error}
        />
      ) : (
        commit.error &&
        !dependents && (
          <ErrorCallout title="Nothing was changed" error={commit.error}>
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
          </p>
          {commit.error && <ErrorCallout title="Nothing was changed" error={commit.error} />}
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
                    <ul className="danger-facts" aria-label="What the delete reaches">
                      {dependents
                        .filter((d) => d.rowCount > 0n)
                        .map((d, i) => (
                          <li key={i} className="chip chip-danger chip-name">
                            {countOf(Number(d.rowCount), "row")} of {d.schema}.{d.name}
                          </li>
                        ))}
                    </ul>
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
