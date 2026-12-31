import { DangerDialog } from "~/components/danger-dialog";
import { countOf, formatCount } from "~/lib/text";
import { pairName } from "./data-plan";
import type { Run } from "./data-run";
import {
  checkedOf,
  countOfKind,
  pickOf,
  rowsOf,
  type Checked,
  type Selection,
} from "./data-selection";

/**
 * DeleteDialog asks before a sync deletes rows of the target, and names each table and how many. One table's
 * deletes take its name typed; several take the target schema's, which is also what a compare pointed the wrong
 * way round would get wrong.
 */
export function DeleteDialog({
  open,
  targetName,
  targetSchema,
  run,
  selection,
  checked,
  onApply,
  onClose,
}: {
  open: boolean;
  targetName: string;
  targetSchema: string;
  run: Run;
  selection: Selection;
  checked: Checked;
  onApply: () => void;
  onClose: () => void;
}) {
  const tables = checked.deleteTables.map((place) => ({
    name: run.tables[place]!.target,
    pair: pairName(run.tables[place]!),
    rows: checkedOf(pickOf(selection, place).delete, countOfKind(run.results[place], "delete")),
  }));
  const [only] = tables;
  const asked = tables.length === 1 && only ? only.name : targetSchema;
  return (
    <DangerDialog
      open={open}
      label={`Apply to ${targetName}`}
      lead={
        <>
          {countOf(checked.delete, "of the checked rows is", "of the checked rows are")} deleted
          from {targetName}: the target has {checked.delete === 1 ? "it" : "them"} and the source
          does not. Once the sync ends, a deleted row cannot be brought back.
        </>
      }
      facts={tables.map((t) => `${countOf(t.rows, "row")} deleted from ${t.pair}`)}
      factsLabel="What is deleted"
      typed={{
        name: asked,
        label:
          tables.length === 1
            ? `Type ${asked} to delete ${countOf(checked.delete, "row")} of it`
            : `Type ${asked}, the target schema, to delete ${formatCount(checked.delete)} rows of these ${tables.length} tables`,
      }}
      action={`Apply ${countOf(rowsOf(checked), "row")}`}
      onConfirm={onApply}
      onClose={onClose}
    />
  );
}
