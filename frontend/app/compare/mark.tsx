import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faMinus } from "@fortawesome/sharp-solid-svg-icons/faMinus";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faTilde } from "@fortawesome/sharp-solid-svg-icons/faTilde";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import type { Kind } from "./data-selection";

/** MarkAction is what a difference does to the target: it adds, changes, drops, or renames. */
export type MarkAction = "add" | "change" | "drop" | "rename";

const icons: Record<MarkAction, IconDefinition> = {
  add: faPlus,
  change: faTilde,
  drop: faMinus,
  rename: faPen,
};

/** kindMarks are the marks of a row's three kinds: one inserted is added, one updated changed, one deleted dropped. */
export const kindMarks: Record<Kind, MarkAction> = {
  insert: "add",
  update: "change",
  delete: "drop",
};

/** markIcon is an action's sign, for a control that draws its own icon. */
export function markIcon(action: MarkAction): IconDefinition {
  return icons[action];
}

/**
 * Mark is what a difference does, as a sign in a frame. It is for the eye alone: the words beside it say the
 * same to everyone.
 */
export function Mark({ action }: { action: MarkAction }) {
  return (
    <span className="diff-mark" data-action={action} aria-hidden="true">
      <FontAwesomeIcon icon={icons[action]} />
    </span>
  );
}
