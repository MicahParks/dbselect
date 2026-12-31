import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { alarms, altering } from "~/impact/impact";
import { BlocksLead, warnTitle } from "~/impact/impact-warning";
import { useImpact } from "~/impact/use-impact";
import { client } from "~/lib/api";
import { can } from "~/lib/engine";
import { invalidateCatalog } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";
import { ChangesBar } from "./changes-bar";
import { applyEach, changesLabel, Refused, tableId } from "./store";
import { structureCount, structureDrops, tableChanges, type StructureChanges } from "./structure";

function parts(c: StructureChanges): string {
  const kinds: [number, string, string][] = [
    [c.columns.size + c.newColumns.length, "column", "columns"],
    [c.droppedConstraints.size + c.newConstraints.length, "key", "keys"],
    [c.droppedIndexes.size + c.newIndexes.length, "index", "indexes"],
    [c.triggers.size + c.newTriggers.length, "trigger", "triggers"],
    [c.viewQuery === null ? 0 : 1, "query", "queries"],
    [c.comment === null ? 0 : 1, "comment", "comments"],
    [c.rename === "" ? 0 : 1, "new name", "new names"],
  ];
  return kinds
    .filter(([n]) => n > 0)
    .map(([n, one, many]) => `${n} ${n === 1 ? one : many}`)
    .join(" · ");
}

/** applyKey names the mutation that applies a table's structure changes, so its panel can show it working. */
export function applyKey(connectionId: string, table: string): readonly string[] {
  return ["alter-table", connectionId, table];
}

/** StructureBar is a table's pending structure changes: their count, their DDL, Discard, and Apply. */
export function StructureBar(props: { schema: string; name: string; changes: StructureChanges }) {
  return structureCount(props.changes) === 0 ? null : <Bar {...props} />;
}

function Bar({
  schema,
  name,
  changes,
}: {
  schema: string;
  name: string;
  changes: StructureChanges;
}) {
  const { connection, store, pending, structure } = useWorkspace();
  const navigate = useNavigate();
  const table = tableId(schema, name);
  const count = structureCount(changes);
  const drops = structureDrops(changes);
  const transactional = can(connection, Capability.TRANSACTIONAL_DDL);
  const target = { connectionId: connection.id, schema, name };
  const impact = useImpact(
    schema,
    useMemo(
      () =>
        altering(
          name,
          tableChanges(changes).map((p) => p.change),
        ),
      [name, changes],
    ),
    true,
  );
  const loud = alarms(impact.all);

  const apply = useMutation({
    mutationKey: applyKey(connection.id, table),
    mutationFn: async () => {
      const planned = tableChanges(changes);
      if (transactional) {
        await client.alterTable({ ...target, changes: planned.map((p) => p.change) });
        return planned.length;
      }
      return applyEach(
        planned,
        ({ change }) => client.alterTable({ ...target, changes: [change] }),
        ({ key }) => structure.settle(table, key),
      );
    },
    onSuccess: async (applied) => {
      notify(`Applied ${changesLabel(applied).replace("pending ", "structure ")}`);
      structure.discard(table);
      await invalidateCatalog(connection.id);
      if (changes.rename !== "") {
        store.closeTable(schema, name);
        await navigate(tabHref(connection.id, store.openTable(schema, changes.rename)), {
          replace: true,
        });
      }
    },
    onError: () => invalidateCatalog(connection.id),
  });
  const reset = apply.reset;
  useEffect(() => {
    // A change made after a refusal answers it. What settles during an apply is the apply's own.
    if (!apply.isPending) {
      reset();
    }
  }, [changes, reset]);

  const rows = pending.count(table);
  const refused = apply.error instanceof Refused ? apply.error : null;

  return (
    <ChangesBar
      name="Pending structure changes"
      count={count}
      parts={parts(changes)}
      lost={
        <>
          The changes to the structure of{" "}
          <span className="mono">
            {schema}.{name}
          </span>{" "}
          that are not applied will be lost. The database is not changed.
        </>
      }
      plan={{
        key: [target, tableChanges(changes).map((p) => p.change)],
        statements: async (signal) =>
          (
            await client.alterTable(
              {
                ...target,
                changes: tableChanges(changes).map((p) => p.change),
                validateOnly: true,
              },
              { signal },
            )
          ).statements,
      }}
      impact={impact}
      action={{
        label: "Apply",
        hint: transactional
          ? "Apply in one transaction (Ctrl+S)"
          : "Apply one statement at a time: this database cannot roll a schema change back (Ctrl+S)",
        busy: apply.isPending,
        blocked:
          rows > 0 ? `Commit or discard this table's ${changesLabel(rows)} to its rows first.` : "",
        warns:
          drops.length > 0 || loud.length > 0
            ? {
                title: warnTitle(drops.length > 0, loud),
                body: (see) => (
                  <>
                    {drops.length > 0 && (
                      <p className="danger-lead">
                        <FontAwesomeIcon icon={faTriangleExclamation} />
                        <span>
                          These changes drop {drops.join(", ")}. What is dropped is gone
                          {transactional
                            ? " once they are applied"
                            : ", and this database cannot roll it back"}
                          .
                        </span>
                      </p>
                    )}
                    {loud.length > 0 && <BlocksLead loud={loud} onSee={see} />}
                  </>
                ),
              }
            : undefined,
        run: () => apply.mutate(),
      }}
      onDiscard={() => structure.discard(table)}
    >
      {!transactional && (
        <p className="stage-note">
          This database commits each statement of a schema change as it runs. A refused one leaves
          those before it applied.
        </p>
      )}
      {refused ? (
        <ErrorCallout
          title={`${refused.applied} of ${refused.of} changes were applied and stay. The next was refused`}
          error={refused.error}
        />
      ) : (
        apply.error && <ErrorCallout title="Nothing was changed" error={apply.error} />
      )}
    </ChangesBar>
  );
}
