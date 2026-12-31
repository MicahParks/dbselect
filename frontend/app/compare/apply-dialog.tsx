import { useQuery } from "@tanstack/react-query";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import type { SchemaDifference } from "~/gen/dbselect/v1/schema_compare_pb";
import { countOf } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { DangerDialog } from "./danger-dialog";
import { described, droppedTables } from "./model";

/**
 * ApplyDialog asks before a compare's ticked changes drop something or may lose data, and names each. A table's
 * drop takes its name typed, as the Structure tab's does; several take the target schema's, which is also what a
 * compare pointed the wrong way round would get wrong. Changes that come from a file are always asked about, with
 * the whole script to read.
 */
export function ApplyDialog({
  open,
  targetName,
  targetSchema,
  picked,
  transactional,
  script,
  onApply,
  onClose,
}: {
  open: boolean;
  targetName: string;
  targetSchema: string;
  /** picked are the ticked differences, every one that Apply sends. */
  picked: SchemaDifference[];
  /** transactional is a target whose schema changes are applied whole or not at all. */
  transactional: boolean;
  /** script is what the changes of a file run: the file's name, what is left out of it, and every statement. */
  script?: { file: string; leaves: string; statements: () => Promise<string[]> };
  onApply: () => void;
  onClose: () => void;
}) {
  const tables = droppedTables(picked);
  const risky = picked.filter((d) => d.destructive);
  // One table is named by itself; several by the schema they all go from.
  const asked = tables.length === 1 ? tables[0]! : targetSchema;
  const planned = useQuery({
    queryKey: ["compare-script", targetName, picked.map((d) => d.id)],
    queryFn: () => script?.statements() ?? [],
    enabled: open && script !== undefined,
    gcTime: 0,
    staleTime: 0,
  });
  const runs = transactional
    ? "They run in one transaction, all applied or none"
    : "They run one statement at a time and this database cannot roll a schema change back: a refusal leaves those before it applied";
  return (
    <DangerDialog
      open={open}
      label={`Apply to ${targetName}`}
      lead={
        <>
          {script?.leaves && <>{script.leaves} </>}
          {script && risky.length === 0 && (
            <>
              This SQL comes from <span className="mono">{script.file}</span>: read it before it
              runs in {targetName}. {runs}.
            </>
          )}
          {risky.length > 0 && (
            <>
              {countOf(risky.length, "of these changes drops", "of these changes drop")} something
              or may lose data in {targetName}.{" "}
              {transactional
                ? "They run in one transaction, all applied or none, and what is dropped is gone once they are."
                : "They run one statement at a time and this database cannot roll a schema change back: a refusal leaves those before it applied."}
            </>
          )}
        </>
      }
      facts={risky.map(described)}
      factsLabel="What is dropped or may lose data"
      typed={
        tables.length === 0
          ? undefined
          : {
              name: asked,
              label:
                tables.length === 1
                  ? `Type ${asked} to drop it and every row in it`
                  : `Type ${asked}, the target schema, to drop these ${tables.length} tables and every row in them`,
            }
      }
      action={`Apply ${countOf(picked.length, "change")}`}
      danger={risky.length > 0}
      waiting={script !== undefined && planned.data === undefined}
      detail={
        script &&
        (planned.error ? (
          <ErrorCallout
            title="The statements could not be written"
            error={planned.error}
            onRetry={() => void planned.refetch()}
            retrying={planned.isFetching}
          />
        ) : planned.data ? (
          <SqlText
            text={planned.data.join("\n")}
            label="Every statement that will run"
            className="compare-statements"
          />
        ) : (
          <Busy>Writing the statements…</Busy>
        ))
      }
      onConfirm={onApply}
      onClose={onClose}
    />
  );
}
