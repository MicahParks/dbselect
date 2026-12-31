import { useMemo } from "react";

import { TouchedBlock } from "./touched-block";
import { useDependents } from "./use-dependents";

/**
 * RoutineUses says what uses a routine that is about to be dropped, and what becomes of each: what the database
 * refuses the drop for, and what is left to fail. warnings are what else its change loses, said first.
 */
export function RoutineUses({
  schema,
  id,
  name,
  warnings,
}: {
  schema: string;
  /** id is the routine's RoutineDetails.id, and name what a sentence calls it. */
  id: string;
  name: string;
  warnings: string;
}) {
  const changes = useMemo(() => [{ change: { case: "dropRoutine" as const, value: id } }], [id]);
  const touched = useDependents(schema, changes, () => "drop");
  const used = touched.all.some((t) => (t.change.level?.dependencies.length ?? 0) > 0);
  return (
    <>
      {warnings}
      {touched.asked && <TouchedBlock touched={touched} subject={name} />}
      {used && (
        <p className="stage-note">
          It is made again in the same save: what is listed as left broken works again if the new
          one still takes its call.
        </p>
      )}
    </>
  );
}
