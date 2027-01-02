import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { create } from "@bufbuild/protobuf";
import { ConnectError } from "@connectrpc/connect";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { type ReactNode, useId, useMemo, useState } from "react";

import { DangerDialog } from "~/components/danger-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import type { DiagramForeignKey } from "~/gen/dbselect/v1/diagram_pb";
import {
  type ChangedTable,
  ChangesAppliedSchema,
  SchemaChangeSchema,
  TablesChangedSchema,
} from "~/gen/dbselect/v1/schema_compare_pb";
import { alarms, blockedFact } from "~/impact/impact";
import { warnTitle } from "~/impact/impact-warning";
import { useImpact } from "~/impact/use-impact";
import { client, errorMessage, stoppedTitle, unchangedTitle, writesToConfirm } from "~/lib/api";
import { downloadFile } from "~/lib/download";
import { can } from "~/lib/engine";
import { invalidateCatalog } from "~/lib/session";
import { countOf } from "~/lib/text";
import { ChangesBar } from "~/table/changes-bar";
import { changesLabel, tableId } from "~/table/store";
import { useAskWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { afterSent, planOf, type Staged, stagedCount, stagedDrops, stagedParts } from "./design";
import type { Designer } from "./use-designer";

const FILE = "schema-changes.sql";

/** Sent is the staged changes as an Apply sends them. */
type Sent = ReturnType<typeof planOf> & { staged: Staged; count: number };

/** saveSql writes the staged changes' statements to a file, and applies nothing. */
export async function saveSql(
  connectionId: string,
  schema: string,
  staged: Staged,
  keys: readonly DiagramForeignKey[],
): Promise<void> {
  try {
    const { statements } = await client.applySchemaChanges({
      target: { connectionId, schema },
      changes: planOf(staged, keys).changes,
      validateOnly: true,
    });
    downloadFile(FILE, "application/sql", `${statements.join("\n")}\n`);
    notify(`Saved ${countOf(statements.length, "statement")} to ${FILE}. Nothing was applied.`);
  } catch (error) {
    notify(`The statements could not be written: ${errorMessage(error)}`, "danger", 10_000);
  }
}

/** blockedBy says why staged changes can be neither applied nor saved, or nothing. */
export function blockedBy({ problems }: Pick<Designer, "problems">): string {
  const misfits = problems.filter((p) => p.misfit).length;
  if (misfits > 0) {
    return `${countOf(misfits, "pending change")} no longer ${misfits === 1 ? "fits" : "fit"} the database. Fix or remove ${misfits === 1 ? "it" : "them"} first.`;
  }
  return problems[0]?.message ?? "";
}

/** designKey names the mutation that applies a schema's staged changes, so its diagram can show it working. */
export function designKey(connectionId: string, schema: string): readonly string[] {
  return ["apply-design", connectionId, schema];
}

/** Told is one thing Apply warns of, with what does it. */
function Told({
  label,
  lead,
  facts,
  children,
}: {
  label: string;
  lead: string;
  facts: readonly string[];
  children: ReactNode;
}) {
  return (
    <div className="danger-lead">
      <FontAwesomeIcon icon={faTriangleExclamation} />
      <div>
        {lead}
        <ul className="er-dropped-keys" aria-label={label}>
          {facts.map((what) => (
            <li key={what} className="chip chip-danger chip-name">
              {what}
            </li>
          ))}
        </ul>
        {children}
      </div>
    </div>
  );
}

/** DesignBar is a schema's staged changes: their count, their statements, Discard, Save as SQL, and Apply. */
export function DesignBar({
  designer,
  keys,
  onChanged,
}: {
  designer: Designer;
  /** keys are the schema's own foreign keys, which order what is dropped. */
  keys: readonly DiagramForeignKey[];
  /** onChanged is given the tables an Apply was refused over: they are not what was staged against. */
  onChanged: (tables: ChangedTable[]) => void;
}) {
  const { connection, pending, store: tabs } = useWorkspace();
  const askWrite = useAskWrite();
  const saveId = useId();
  const { schema, design, store } = designer;
  const { staged } = design;
  const count = stagedCount(staged);
  const drops = stagedDrops(staged);
  // A table's drop takes a name typed, as it does everywhere: its own, or for several the schema's.
  const tables = [...staged.dropped];
  const named = tables.length === 1 ? tables[0]! : schema;
  const [dropping, setDropping] = useState(false);
  const { changes, parts } = useMemo(() => planOf(staged, keys), [staged, keys]);
  const impact = useImpact(
    schema,
    useMemo(() => changes.map((c) => create(SchemaChangeSchema, c)), [changes]),
    false,
  );
  const loud = alarms(impact.all);
  const blocking = loud.map((j) => blockedFact(j, true));
  const target = { connectionId: connection.id, schema };
  const transactional = can(connection, Capability.TRANSACTIONAL_DDL);
  const statements = async (signal?: AbortSignal) =>
    (await client.applySchemaChanges({ target, changes, validateOnly: true }, { signal }))
      .statements;

  /** answers is what an Apply's refusal left waiting: a change made after it answers it. */
  const [answers, setAnswers] = useState<Staged>();
  // sent is what an Apply sends. What is staged on a Structure tab while it runs is not in it, and still waits after.
  const sent = { staged, changes, parts, count };
  const apply = useMutation({
    mutationKey: designKey(connection.id, schema),
    mutationFn: async ({ confirmed, sent }: { confirmed: boolean; sent: Sent }) => {
      const touched = [...sent.staged.changes.keys(), ...sent.staged.dropped];
      await client.applySchemaChanges({
        target,
        changes: sent.changes,
        stagedAgainst: { tables: touched.flatMap((name) => store.readOf(schema, name) ?? []) },
        writesConfirmed: confirmed,
      });
    },
    onSuccess: async (_, { sent }) => {
      notify(`Applied ${changesLabel(sent.count).replace("pending ", "structure ")}`);
      const rest = afterSent(store.design(schema).staged, sent.staged, sent.parts);
      const waits = stagedCount(rest) > 0;
      if (waits) {
        store.settle(schema, rest);
      } else {
        store.discard(schema);
      }
      for (const name of sent.staged.dropped) {
        tabs.closeTable(schema, name);
      }
      for (const [name, c] of sent.staged.changes) {
        if (c.rename !== "" && tabs.closeTable(schema, name)) {
          tabs.openTable(schema, c.rename);
        }
      }
      await invalidateCatalog(connection.id);
      if (waits) {
        await designer.rebase();
      }
    },
    onError: async (error, { sent }) => {
      const details = error instanceof ConnectError ? error : undefined;
      const unasked = writesToConfirm(error);
      if (unasked) {
        askWrite({
          title: `Apply ${changesLabel(sent.count)}`,
          confirmLabel: "Apply",
          lead: "This will run:",
          statements: unasked.statements.map((s) => s.sql),
          run: () => apply.mutate({ confirmed: true, sent }),
        });
        return;
      }
      const changed = details?.findDetails(TablesChangedSchema)[0];
      const partly = details?.findDetails(ChangesAppliedSchema)[0];
      if (partly && partly.changes.length > 0) {
        const applied = partly.changes.flatMap((at) => sent.parts[at] ?? []);
        store.settle(schema, afterSent(store.design(schema).staged, sent.staged, applied));
      }
      await invalidateCatalog(connection.id);
      if (changed || partly) {
        await designer.rebase();
      }
      if (changed) {
        onChanged(changed.tables);
      }
      setAnswers(store.design(schema).staged);
    },
  });
  const { isPending } = apply;

  const rows = [...staged.changes.keys(), ...staged.dropped].find(
    (name) => pending.count(tableId(schema, name)) > 0,
  );
  const problem = blockedBy(designer);
  const readOnly = connection.readOnly
    ? "This session is read-only, so nothing is applied from it."
    : "";
  const blocked =
    readOnly ||
    problem ||
    (rows === undefined
      ? ""
      : `Commit or discard the pending changes to the rows of ${rows} first.`);
  const details = apply.error instanceof ConnectError ? apply.error : undefined;
  const partly = details?.findDetails(ChangesAppliedSchema)[0];
  const said =
    apply.error &&
    answers === staged &&
    !writesToConfirm(apply.error) &&
    !details?.findDetails(TablesChangedSchema).length;

  return (
    <>
      <ChangesBar
        name="Pending diagram changes"
        count={count}
        parts={stagedParts(staged)}
        lost={
          <>
            Every change to the tables of <span className="mono">{schema}</span> that is not applied
            will be lost, those of their Structure tabs included. The database is not changed.
          </>
        }
        plan={{ key: [target, changes], statements }}
        impact={impact}
        several
        action={{
          label: "Apply",
          hint: transactional
            ? "Apply in one transaction (Ctrl+S)"
            : "Apply one statement at a time: this database cannot roll a schema change back (Ctrl+S)",
          busy: isPending,
          blocked,
          warns:
            drops.length > 0 || loud.length > 0
              ? {
                  title: warnTitle(drops.length > 0, loud),
                  body: () => (
                    <>
                      {drops.length > 0 && (
                        <Told label="Dropped" facts={drops} lead="These changes drop:">
                          What is dropped is gone
                          {transactional
                            ? " once they are applied"
                            : ", and this database cannot roll it back"}
                          .
                        </Told>
                      )}
                      {loud.length > 0 && (
                        <Told
                          label="What blocks a table"
                          facts={blocking}
                          lead="These keep others from a table as they run:"
                        >
                          How long it lasts grows with the table.
                        </Told>
                      )}
                    </>
                  ),
                }
              : undefined,
          asks: tables.length > 0,
          run: () =>
            tables.length > 0
              ? setDropping(true)
              : apply.mutate({ confirmed: connection.confirmWrites, sent }),
        }}
        onDiscard={() => store.discard(schema)}
        extra={
          <>
            <wa-button
              id={saveId}
              size="s"
              appearance="outlined"
              disabled={isPending || problem !== ""}
              onClick={() => void saveSql(connection.id, schema, staged, keys)}
            >
              Save as SQL…
            </wa-button>
            <wa-tooltip for={saveId}>
              {problem || `Save the statements to ${FILE}, and apply nothing`}
            </wa-tooltip>
          </>
        }
      >
        {readOnly !== "" ? (
          <p className="stage-note">{readOnly}</p>
        ) : (
          !transactional && (
            <p className="stage-note">
              This database commits each statement of a schema change as it runs. A refused one
              leaves those before it applied.
            </p>
          )
        )}
        {said &&
          (partly && partly.applied > 0 ? (
            <ErrorCallout
              title={stoppedTitle(
                apply.error,
                `${partly.changes.length} of ${apply.variables?.sent.parts.length} changes were applied and stay`,
              )}
              error={apply.error}
            >
              <ul className="er-applied mono" aria-label="Statements that were applied">
                {partly.statements.slice(0, partly.applied).map((text, i) => (
                  <li key={i}>{text}</li>
                ))}
              </ul>
            </ErrorCallout>
          ) : (
            <ErrorCallout title={unchangedTitle(apply.error)} error={apply.error} />
          ))}
      </ChangesBar>
      <DangerDialog
        open={dropping}
        label={`Apply ${changesLabel(count)}`}
        lead={
          transactional
            ? "These run in one transaction, all applied or none, and what is dropped is gone once they are."
            : "These run one statement at a time and this database cannot roll a schema change back: a refusal leaves those before it applied."
        }
        facts={[...drops, ...blocking]}
        factsLabel={blocking.length > 0 ? "What is dropped, or blocks a table" : "What is dropped"}
        typed={{
          name: named,
          label:
            tables.length === 1
              ? `Type ${named} to drop it and every row in it`
              : `Type ${named}, the schema, to drop these ${tables.length} tables and every row in them`,
        }}
        action="Apply"
        onConfirm={() => {
          setDropping(false);
          apply.mutate({ confirmed: true, sent });
        }}
        onClose={() => setDropping(false)}
      />
    </>
  );
}
