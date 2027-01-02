import { RelationKind } from "~/gen/dbselect/v1/catalog_pb";

/** isStoredTable is a relation that holds its rows itself, partitioned or not: no view, and no foreign table. */
export function isStoredTable(kind: RelationKind): boolean {
  return kind === RelationKind.TABLE || kind === RelationKind.PARTITIONED_TABLE;
}
