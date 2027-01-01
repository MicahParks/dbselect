import {
  type ColumnDetails,
  ConstraintKind,
  type RelationDetails,
} from "~/gen/dbselect/v1/catalog_pb";
import type { MetaColumn, MetaRow, RowChip } from "~/grid/meta-grid";
import { formatBytes, formatCount } from "~/lib/text";
import type { ColumnTarget } from "./column-drawer";
import type { StoredColumn, StructureChanges, StructureStore } from "./structure";

const constraintLabels: Record<ConstraintKind, string> = {
  [ConstraintKind.UNSPECIFIED]: "",
  [ConstraintKind.PRIMARY_KEY]: "primary key",
  [ConstraintKind.UNIQUE]: "unique",
  [ConstraintKind.CHECK]: "check",
  [ConstraintKind.FOREIGN_KEY]: "foreign key",
  [ConstraintKind.EXCLUSION]: "exclusion",
};

/** yesNo is a flag as the schema editor says it, in a listing and in a fact tile. */
export const yesNo = (on: boolean) => (on ? "yes" : "no");

/** indexText is an index's definition, and what it has that the definition leaves out. */
const indexText = ({ definition, settings }: { definition: string; settings: string[] }) =>
  [definition, settings.join(", ")].filter(Boolean).join(" · ");

/** indexColumns are an index's columns, then those it only holds, as its statement writes them. */
const indexColumns = ({ columns, include }: { columns: string[]; include: string[] }) =>
  [columns.join(", "), include.length > 0 ? `INCLUDE (${include.join(", ")})` : ""]
    .filter(Boolean)
    .join(" ");

/** changed keeps the parts of was that differ from now: what an edited row shows struck beside its new values. */
function changed(was: Record<string, string>, now: Record<string, unknown>) {
  return Object.fromEntries(Object.entries(was).filter(([field, value]) => now[field] !== value));
}

/** newTriggerName is the name a new trigger's statement gives it, for its row before it is applied. */
function newTriggerName(definition: string): string {
  return /\bTRIGGER\s+([^\s(]+)/i.exec(definition)?.[1] ?? "new trigger";
}

/** references is what a foreign key references, as a listing shows it, or nothing for another kind. */
function references(c: {
  referencedSchema: string;
  referencedTable: string;
  referencedColumns: string[];
}): string {
  return c.referencedTable
    ? `${c.referencedSchema}.${c.referencedTable} (${c.referencedColumns.join(", ")})`
    : "";
}

/** Listing is what a section's MetaGrid draws: its columns at the panel's width, and its rows. */
interface Listing {
  columns: MetaColumn[];
  rows: MetaRow[];
}

/**
 * Listed is what every listing is drawn from: the relation, its pending changes and the store that takes more, and
 * the panel's width.
 */
export interface Listed {
  relation: RelationDetails;
  changes: StructureChanges;
  structure: StructureStore;
  /** table is the relation's id in the store. */
  table: string;
  /** narrow is a panel too narrow for a listing's columns side by side: they go under the first. */
  narrow: boolean;
  /** medium is a panel too narrow for a definition's column: it goes under the name. */
  medium: boolean;
  /** chips are what is said of a pending change on its row, by the change's key. */
  chips: ReadonlyMap<string, RowChip>;
}

/** clausesOf is what a column is declared with beside its type, as the database writes it. */
function clausesOf(c: ColumnDetails): string {
  return [c.collation, c.beyond].filter((clause) => clause !== "").join(" ");
}

/**
 * columnListing is the relation's columns, each pending column's state, and what can be done to it. comments is a
 * connection that sets a column's comment, so the listing has a Comment column; editable is a table whose columns
 * can change; onUsedBy shows what uses a column, where the connection can say.
 */
export function columnListing(
  { relation, changes, structure, table, narrow, chips }: Listed,
  comments: boolean,
  editable: boolean,
  onEdit: (target: ColumnTarget) => void,
  onUsedBy?: (column: string) => void,
): Listing {
  const commented =
    comments ||
    relation.columns.some((c) => c.comment !== "") ||
    [...changes.columns.values()].some((edit) => edit.comment !== undefined);
  // A collation, a mask, SPARSE: what a few columns are declared with has no column of its own.
  const clauses = relation.columns.some((c) => clausesOf(c) !== "")
    ? [{ field: "clauses", mono: true }]
    : undefined;
  const columns: MetaColumn[] = narrow
    ? [
        {
          field: "name",
          label: "Column",
          flex: 1,
          minWidth: 150,
          mono: true,
          under: [
            { field: "type", mono: true },
            ...(clauses ?? []),
            { field: "default", label: "default", mono: true },
            { field: "comment" },
          ],
        },
        { field: "nullable", label: "Null", width: 64 },
      ]
    : [
        { field: "name", label: "Column", flex: 1.2, minWidth: 120, mono: true, under: clauses },
        { field: "type", label: "Type", flex: 1.5, minWidth: 120, mono: true },
        { field: "nullable", label: "Nullable", width: 88 },
        { field: "default", label: "Default", flex: 1.6, minWidth: 120, mono: true },
        ...(commented
          ? [{ field: "comment", label: "Comment", flex: 1.4, minWidth: 100 } as MetaColumn]
          : []),
      ];
  const rows: MetaRow[] = [
    ...relation.columns.map((c): MetaRow => {
      const edit = changes.columns.get(c.name);
      const now: StoredColumn = {
        name: edit?.rename ?? c.name,
        dataType: edit?.dataType ?? c.dataType,
        nullable: edit?.nullable ?? c.nullable,
        defaultValue: edit?.defaultValue ?? c.defaultValue,
        comment: edit?.comment ?? c.comment,
      };
      const restore = {
        label: "Restore",
        name: `Restore column ${c.name}`,
        run: () => structure.restoreColumn(table, c.name),
      };
      const usedBy = onUsedBy
        ? [
            {
              label: "Used by…",
              name: `Used by… for column ${c.name}`,
              run: () => onUsedBy(c.name),
            },
          ]
        : [];
      // A dump's column says that it is generated, and its statement how.
      const storedDefault = c.generated
        ? c.generated === "generated"
          ? c.generated
          : `generated: ${c.generated}`
        : c.identity
          ? `identity (${c.identity})`
          : c.defaultValue;
      const typed = (dataType: string) => (c.invisible ? `${dataType} invisible` : dataType);
      const row = {
        name: now.name,
        type: typed(now.dataType),
        nullable: yesNo(now.nullable),
        default: edit?.defaultValue !== undefined ? edit.defaultValue : storedDefault,
        comment: now.comment,
      };
      return {
        ...row,
        clauses: clausesOf(c),
        pk: c.primaryKey,
        state: edit?.dropped ? "deleted" : edit ? "edited" : "",
        was: changed(
          {
            name: c.name,
            type: typed(c.dataType),
            nullable: yesNo(c.nullable),
            default: storedDefault,
            comment: c.comment,
          },
          row,
        ),
        chip: chips.get(`drop-column:${c.name}`) ?? chips.get(`alter-column:${c.name}`),
        actions: !editable
          ? usedBy
          : edit?.dropped
            ? [...usedBy, restore]
            : [
                ...usedBy,
                {
                  label: "Edit",
                  name: `Edit column ${c.name}`,
                  run: () => onEdit({ kind: "stored", name: c.name, column: now }),
                },
                ...(edit ? [restore] : []),
                {
                  label: "Drop",
                  name: `Drop column ${c.name}`,
                  danger: true,
                  run: () => structure.dropColumn(table, c.name),
                },
              ],
      };
    }),
    ...changes.newColumns.map(({ id, ...added }): MetaRow => ({
      name: added.name,
      type: added.dataType,
      nullable: yesNo(added.nullable),
      default: added.defaultValue,
      comment: "",
      state: "inserted",
      actions: [
        {
          label: "Edit",
          name: `Edit column ${added.name}`,
          run: () => onEdit({ kind: "pending", id, column: added }),
        },
        {
          label: "Remove",
          name: `Remove column ${added.name}`,
          run: () => structure.settle(table, `add-column:${id}`),
        },
      ],
    })),
  ];
  return { columns, rows };
}

/** keyListing is the relation's keys and constraints, and the new ones. droppable is a kind the connection drops. */
export function keyListing(
  { relation, changes, structure, table, narrow, medium, chips }: Listed,
  droppable: (kind: ConstraintKind) => boolean,
): Listing {
  const columns: MetaColumn[] = narrow
    ? [
        {
          field: "name",
          label: "Name",
          flex: 1,
          minWidth: 180,
          mono: true,
          under: [
            { field: "kind" },
            { field: "columns", label: "on", mono: true },
            { field: "references", label: "references", mono: true },
            { field: "definition", mono: true },
          ],
        },
      ]
    : [
        {
          field: "name",
          label: "Name",
          flex: medium ? 2 : 1.4,
          minWidth: medium ? 170 : 150,
          mono: true,
          under: medium ? [{ field: "definition", mono: true }] : undefined,
        },
        { field: "kind", label: "Kind", width: 108 },
        { field: "columns", label: "Columns", flex: 1, minWidth: 100, mono: true },
        { field: "references", label: "References", flex: 1, minWidth: 120, mono: true },
        ...(medium
          ? []
          : [
              {
                field: "definition",
                label: "Definition",
                flex: 2,
                minWidth: 170,
                mono: true,
              } as MetaColumn,
            ]),
      ];
  const rows: MetaRow[] = [
    ...relation.constraints.map((c): MetaRow => {
      const dropped = changes.droppedConstraints.has(c.name);
      return {
        name: c.name,
        kind: constraintLabels[c.kind],
        columns: c.columns.join(", "),
        references: references(c),
        definition: c.definition,
        state: dropped ? "deleted" : "",
        chip: chips.get(`drop-constraint:${c.name}`),
        actions: !droppable(c.kind)
          ? []
          : dropped
            ? [
                {
                  label: "Restore",
                  name: `Restore constraint ${c.name}`,
                  run: () => structure.settle(table, `drop-constraint:${c.name}`),
                },
              ]
            : [
                {
                  label: "Drop",
                  name: `Drop constraint ${c.name}`,
                  danger: true,
                  run: () => structure.dropConstraint(table, c.name, c.kind),
                },
              ],
      };
    }),
    ...changes.newConstraints.map((c): MetaRow => ({
      name: c.name || "named by the database",
      kind: constraintLabels[c.kind],
      columns: c.columns.join(", "),
      references: references(c),
      definition: c.check || c.onDelete,
      state: "inserted",
      actions: [
        {
          label: "Remove",
          name: `Remove the new ${constraintLabels[c.kind]} on ${c.columns.join(", ") || c.check}`,
          run: () => structure.settle(table, `add-constraint:${c.id}`),
        },
      ],
    })),
  ];
  return { columns, rows };
}

/**
 * indexListing is the relation's indexes, and the new ones. editable is a table whose indexes can be dropped: a
 * primary key's and a constraint's index go with them, so they have no Drop of their own.
 */
export function indexListing(
  { relation, changes, structure, table, narrow, medium, chips }: Listed,
  editable: boolean,
): Listing {
  const columns: MetaColumn[] = narrow
    ? [
        {
          field: "name",
          label: "Index",
          flex: 1,
          minWidth: 180,
          mono: true,
          under: [
            { field: "columns", label: "on", mono: true },
            { field: "flags" },
            { field: "method", label: "method" },
            { field: "size", label: "size" },
            { field: "definition", mono: true },
          ],
        },
      ]
    : [
        {
          field: "name",
          label: "Index",
          flex: medium ? 2 : 1.4,
          minWidth: medium ? 170 : 150,
          mono: true,
          under: medium ? [{ field: "definition", mono: true }] : undefined,
        },
        { field: "method", label: "Method", width: 84 },
        { field: "flags", label: "Flags", width: 104 },
        { field: "columns", label: "Columns", flex: 1, minWidth: 100, mono: true },
        { field: "size", label: "Size", width: 80, align: "end" },
        ...(medium
          ? []
          : [
              {
                field: "definition",
                label: "Definition",
                flex: 2,
                minWidth: 180,
                mono: true,
              } as MetaColumn,
            ]),
      ];
  const constraintNames = new Set(relation.constraints.map((c) => c.name));
  const rows: MetaRow[] = [
    ...relation.indexes.map((i): MetaRow => {
      const dropped = changes.droppedIndexes.has(i.name);
      const own = editable && !i.primary && !constraintNames.has(i.name);
      return {
        name: i.name,
        method: i.method,
        flags: [i.primary ? "primary" : "", i.unique ? "unique" : ""].filter(Boolean).join(", "),
        columns: indexColumns(i),
        size: formatBytes(i.sizeBytes),
        definition: indexText(i),
        state: dropped ? "deleted" : "",
        chip: chips.get(`drop-index:${i.name}`),
        actions: !own
          ? []
          : dropped
            ? [
                {
                  label: "Restore",
                  name: `Restore index ${i.name}`,
                  run: () => structure.settle(table, `drop-index:${i.name}`),
                },
              ]
            : [
                {
                  label: "Drop",
                  name: `Drop index ${i.name}`,
                  danger: true,
                  run: () => structure.dropIndex(table, i.name),
                },
              ],
      };
    }),
    ...changes.newIndexes.map((i): MetaRow => ({
      name: i.name || `${relation.name}_${i.columns.join("_")}_idx`,
      method: "",
      flags: i.unique ? "unique" : "",
      columns: i.columns.join(", "),
      size: "",
      definition: "",
      state: "inserted",
      actions: [
        {
          label: "Remove",
          name: `Remove the new index on ${i.columns.join(", ")}`,
          run: () => structure.settle(table, `add-index:${i.id}`),
        },
      ],
    })),
  ];
  return { columns, rows };
}

/**
 * TriggerEditor opens a trigger's statement to edit: trigger is its name, empty for a new one, label the drawer's
 * title, and save what saving the text stages.
 */
type TriggerEditor = (
  trigger: string,
  label: string,
  text: string,
  save: (text: string) => void,
) => void;

/**
 * triggerListing is the table's triggers, and the new ones. editable is a connection that edits them, toggles one
 * that disables and enables them.
 */
export function triggerListing(
  { relation, changes, structure, table, narrow }: Listed,
  editable: boolean,
  toggles: boolean,
  onEdit: TriggerEditor,
): Listing {
  const columns: MetaColumn[] = narrow
    ? [
        {
          field: "name",
          label: "Trigger",
          flex: 1,
          minWidth: 160,
          mono: true,
          under: [
            { field: "enabled", label: "enabled" },
            { field: "definition", mono: true },
          ],
        },
      ]
    : [
        { field: "name", label: "Trigger", flex: 1, minWidth: 140, mono: true },
        { field: "enabled", label: "Enabled", width: 92 },
        { field: "definition", label: "Definition", flex: 3, minWidth: 220, mono: true },
      ];
  const rows: MetaRow[] = [
    ...relation.triggers.map((t): MetaRow => {
      const edit = changes.triggers.get(t.name);
      const was = { definition: t.definition, enabled: t.enabled };
      const now = {
        definition: edit?.definition ?? t.definition,
        enabled: edit?.enabled ?? t.enabled,
      };
      const restore = {
        label: "Restore",
        name: `Restore trigger ${t.name}`,
        run: () => structure.restoreTrigger(table, t.name),
      };
      const row = { name: t.name, enabled: yesNo(now.enabled), definition: now.definition };
      return {
        ...row,
        state: edit?.dropped ? "deleted" : edit ? "edited" : "",
        was: changed({ enabled: yesNo(t.enabled), definition: t.definition }, row),
        actions: !editable
          ? []
          : edit?.dropped
            ? [restore]
            : [
                {
                  label: "Edit",
                  name: `Edit trigger ${t.name}`,
                  run: () =>
                    onEdit(t.name, `Trigger ${t.name}`, now.definition, (text) =>
                      structure.editTrigger(table, t.name, was, { ...now, definition: text }),
                    ),
                },
                ...(toggles
                  ? [
                      {
                        label: now.enabled ? "Disable" : "Enable",
                        name: `${now.enabled ? "Disable" : "Enable"} trigger ${t.name}`,
                        run: () =>
                          structure.editTrigger(table, t.name, was, {
                            ...now,
                            enabled: !now.enabled,
                          }),
                      },
                    ]
                  : []),
                ...(edit ? [restore] : []),
                {
                  label: "Drop",
                  name: `Drop trigger ${t.name}`,
                  danger: true,
                  run: () => structure.dropTrigger(table, t.name),
                },
              ],
      };
    }),
    ...changes.newTriggers.map(({ id, definition }): MetaRow => {
      const named = newTriggerName(definition);
      return {
        name: named,
        enabled: "yes",
        definition,
        state: "inserted",
        actions: [
          {
            label: "Edit",
            name: `Edit the new trigger ${named}`,
            run: () =>
              onEdit("", "New trigger", definition, (text) =>
                structure.updateNewTrigger(table, id, text),
              ),
          },
          {
            label: "Remove",
            name: `Remove the new trigger ${named}`,
            run: () => structure.settle(table, `add-trigger:${id}`),
          },
        ],
      };
    }),
  ];
  return { columns, rows };
}

/** partitionListing is a table's partitions, the largest the database listed. */
export function partitionListing({ relation, narrow }: Listed): Listing {
  const columns: MetaColumn[] = narrow
    ? [
        {
          field: "name",
          label: "Partition",
          flex: 1,
          minWidth: 120,
          mono: true,
          under: [
            { field: "parts", label: "parts" },
            { field: "uncompressed", label: "uncompressed" },
          ],
        },
        { field: "rows", label: "Rows", width: 96, align: "end" },
        { field: "size", label: "Size", width: 84, align: "end" },
      ]
    : [
        { field: "name", label: "Partition", flex: 1, minWidth: 140, mono: true },
        { field: "rows", label: "Rows", width: 130, align: "end" },
        ...(relation.partitions.some((p) => p.partCount > 0)
          ? [{ field: "parts", label: "Parts", width: 80, align: "end" } as MetaColumn]
          : []),
        { field: "size", label: "Size", width: 100, align: "end" },
        ...(relation.partitions.some((p) => p.uncompressedSizeBytes > 0n)
          ? [
              {
                field: "uncompressed",
                label: "Uncompressed",
                width: 140,
                align: "end",
              } as MetaColumn,
            ]
          : []),
      ];
  const rows = relation.partitions.map((p) => ({
    name: p.name,
    rows: formatCount(p.rowCount),
    parts: p.partCount > 0 ? formatCount(p.partCount) : "",
    size: formatBytes(p.sizeBytes),
    uncompressed: p.uncompressedSizeBytes > 0n ? formatBytes(p.uncompressedSizeBytes) : "",
  }));
  return { columns, rows };
}
