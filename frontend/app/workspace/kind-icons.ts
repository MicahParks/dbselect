import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faBox } from "@fortawesome/sharp-solid-svg-icons/faBox";
import { faEye } from "@fortawesome/sharp-solid-svg-icons/faEye";
import { faFunction } from "@fortawesome/sharp-solid-svg-icons/faFunction";
import { faLayerGroup } from "@fortawesome/sharp-solid-svg-icons/faLayerGroup";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { faTableColumns } from "@fortawesome/sharp-solid-svg-icons/faTableColumns";

import { RelationKind, type Schema } from "~/gen/dbselect/v1/catalog_pb";
import type { RoutineTab, TableTab } from "./store";

/** relationIcons is the icon of each kind of relation: in the catalog, on its tab, and at the head of its pane. */
export const relationIcons = {
  [RelationKind.TABLE]: faTable,
  [RelationKind.PARTITIONED_TABLE]: faTableColumns,
  [RelationKind.VIEW]: faEye,
  [RelationKind.MATERIALIZED_VIEW]: faLayerGroup,
  [RelationKind.FOREIGN_TABLE]: faPlug,
  [RelationKind.UNSPECIFIED]: faTable,
};

/** routineIcon is a function's and a procedure's, and packageIcon a package's. */
export const routineIcon = faFunction;
export const packageIcon = faBox;

/**
 * tabIcon is the icon of a table's or a routine's tab, the one at the head of its pane: a view's tab is told from a
 * table's, and a package's from a function's. Until the catalog is read it is a table's or a function's.
 */
export function tabIcon(
  tab: TableTab | RoutineTab,
  schemas: readonly Schema[] | undefined,
): IconDefinition {
  const schema = schemas?.find((s) => s.name === tab.schema);
  if (tab.kind === "routine") {
    return schema?.packages.some((p) => p.name === tab.routineId) ? packageIcon : routineIcon;
  }
  const relation = schema?.relations.find((r) => r.name === tab.name);
  return relationIcons[relation?.kind ?? RelationKind.TABLE];
}
