import type { SchemaDifference } from "~/gen/dbselect/v1/schema_compare_pb";
import { countOf } from "~/lib/text";
import { DangerDialog } from "./danger-dialog";
import { described, droppedTables } from "./model";

/**
 * ApplyDialog asks before a compare's ticked changes drop something or may lose data, and names each. A table's
 * drop takes its name typed, as the Structure tab's does; several take the target schema's, which is also what a
 * compare pointed the wrong way round would get wrong.
 */
export function ApplyDialog({
  open,
  targetName,
  targetSchema,
  picked,
  transactional,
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
  onApply: () => void;
  onClose: () => void;
}) {
  const tables = droppedTables(picked);
  const risky = picked.filter((d) => d.destructive);
  // One table is named by itself; several by the schema they all go from.
  const asked = tables.length === 1 ? tables[0]! : targetSchema;
  return (
    <DangerDialog
      open={open}
      label={`Apply to ${targetName}`}
      lead={
        <>
          {countOf(risky.length, "of these changes drops", "of these changes drop")} something or
          may lose data in {targetName}.{" "}
          {transactional
            ? "They run in one transaction, all applied or none, and what is dropped is gone once they are."
            : "They run one statement at a time and this database cannot roll a schema change back: a refusal leaves those before it applied."}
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
      onConfirm={onApply}
      onClose={onClose}
    />
  );
}
