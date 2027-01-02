import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { faArrowsLeftRight } from "@fortawesome/sharp-solid-svg-icons/faArrowsLeftRight";
import { ConnectError } from "@connectrpc/connect";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { afterPalette, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { applyWarning } from "~/dependencies/apply-warning";
import { type Shown, TouchedBlock, TouchedChip } from "~/dependencies/touched-block";
import { type Touched, useRemake } from "~/dependencies/use-dependents";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { ChangesAppliedSchema } from "~/gen/dbselect/v1/schema_compare_pb";
import { alarms, altering } from "~/impact/impact";
import { BlocksLead, warnTitle } from "~/impact/impact-warning";
import { useImpact } from "~/impact/use-impact";
import { client, stoppedTitle, tookSomething, unchangedTitle } from "~/lib/api";
import { can } from "~/lib/engine";
import { useLasting } from "~/lib/lasting";
import { invalidateCatalog } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";
import { ChangesBar } from "./changes-bar";
import { applyEach, changesLabel, Refused, tableId } from "./store";
import {
  replacesKeys,
  replacesPrograms,
  structureCount,
  structureDrops,
  tableChanges,
  type StructureChanges,
} from "./structure";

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
export function StructureBar(props: BarProps) {
  return structureCount(props.changes) === 0 ? null : <Bar {...props} />;
}

interface BarProps {
  schema: string;
  name: string;
  changes: StructureChanges;
  /** touched is what uses what the changes drop or retype, and uses is whether the bar lists it. */
  touched: Touched;
  uses: Shown;
}

function Bar({ schema, name, changes, touched, uses }: BarProps) {
  const { connection, store, pending, structure } = useWorkspace();
  const navigate = useNavigate();
  const table = tableId(schema, name);
  const count = structureCount(changes);
  const drops = structureDrops(changes);
  const transactional = can(connection, Capability.TRANSACTIONAL_DDL);
  const target = { connectionId: connection.id, schema, name };
  const remake = useRemake(touched.all);
  const remakeViews = remake.refs;
  const reading = useLasting(touched.reading);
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
      // What is staged while this runs is not in it, and waits for the next.
      const planned = tableChanges(changes);
      const to = changes.rename === "" ? table : tableId(schema, changes.rename);
      const sent = { rename: changes.rename };
      if (transactional) {
        await client.alterTable({
          ...target,
          changes: planned.map((p) => p.change),
          remakeViews,
        });
        structure.applied(table, planned, to);
        return { ...sent, applied: planned.length };
      }
      if (replacesKeys(changes)) {
        // Sent apart, the old key would be gone by the time the new one is refused.
        try {
          await client.alterTable({ ...target, changes: planned.map((p) => p.change) });
        } catch (error) {
          const details = error instanceof ConnectError ? error : undefined;
          const places = details?.findDetails(ChangesAppliedSchema)[0]?.changes ?? [];
          structure.applied(
            table,
            places.flatMap((at) => planned[at] ?? []),
          );
          throw places.length > 0 ? new Refused(places.length, planned.length, error) : error;
        }
        structure.applied(table, planned, to);
        return { ...sent, applied: planned.length };
      }
      const applied = await applyEach(
        planned,
        ({ change }) => client.alterTable({ ...target, changes: [change] }),
        (step) => structure.applied(table, [step]),
      );
      structure.applied(table, [], to);
      return { ...sent, applied };
    },
    onSuccess: async ({ applied, rename }) => {
      notify(`Applied ${changesLabel(applied).replace("pending ", "structure ")}`);
      await invalidateCatalog(connection.id);
      if (rename !== "") {
        store.closeTable(schema, name);
        await navigate(tabHref(connection.id, store.openTable(schema, rename)), {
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

  useCommands(() =>
    touched.asked
      ? [
          {
            id: `structure:${table}:touch`,
            group: "This table",
            label: "What these changes touch",
            detail: `${schema}.${name}`,
            icon: faArrowsLeftRight,
            keywords: "dependencies dependents used by break stop drop type",
            run: () => afterPalette(uses.show),
          },
        ]
      : [],
  );

  const replaced = useQuery({
    queryKey: ["structure-warnings", target, tableChanges(changes).map((p) => p.change)],
    queryFn: async ({ signal }) =>
      (
        await client.alterTable(
          {
            ...target,
            changes: tableChanges(changes).map((p) => p.change),
            validateOnly: true,
          },
          { signal },
        )
      ).warnings,
    enabled: !transactional && (replacesPrograms(changes) || replacesKeys(changes)),
    gcTime: 0,
    retry: false,
  });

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
        key: [target, tableChanges(changes).map((p) => p.change), remakeViews],
        statements: async (signal) =>
          (
            await client.alterTable(
              {
                ...target,
                changes: tableChanges(changes).map((p) => p.change),
                validateOnly: true,
                remakeViews,
              },
              { signal },
            )
          ).statements,
      }}
      chips={<TouchedChip touches={touched.all} shown={uses} />}
      impact={impact}
      several={remakeViews.length > 0}
      action={{
        label: "Apply",
        hint: transactional
          ? "Apply in one transaction (Ctrl+S)"
          : "Apply one statement at a time: this database cannot roll a schema change back (Ctrl+S)",
        busy: apply.isPending,
        blocked:
          rows > 0 ? `Commit or discard this table's ${changesLabel(rows)} to its rows first.` : "",
        warns: applyWarning(
          touched,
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
        ),
        run: () => apply.mutate(),
      }}
      onDiscard={() => structure.discard(table)}
    >
      {touched.asked && (uses.open || reading || touched.error) && (
        <TouchedBlock
          touched={touched}
          subject="these"
          heading="What these changes touch"
          asked={uses.open ? uses.asked : 0}
          remake={remake}
        />
      )}
      {!transactional && (
        <p className="stage-note">
          This database commits each statement of a schema change as it runs. A refused one leaves
          those before it applied.
        </p>
      )}
      {replaced.data?.map((warning) => (
        <p key={warning} className="stage-note">
          {warning}
        </p>
      ))}
      {refused ? (
        <ErrorCallout
          title={
            tookSomething(refused.error)
              ? `${name} may be without something that a change dropped`
              : stoppedTitle(
                  refused.error,
                  `${refused.applied} of ${refused.of} changes were applied and stay`,
                )
          }
          error={refused.error}
        />
      ) : (
        apply.error && (
          <ErrorCallout
            title={
              tookSomething(apply.error)
                ? `${name} may be without something that a change dropped`
                : unchangedTitle(apply.error)
            }
            error={apply.error}
          />
        )
      )}
    </ChangesBar>
  );
}
