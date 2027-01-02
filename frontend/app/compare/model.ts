import {
  DifferenceAction,
  SchemaObjectKind,
  type SchemaChange,
  type SchemaDifference,
} from "~/gen/dbselect/v1/schema_compare_pb";

/** Overrides are the differences whose box the customer has turned, by difference: the rest are as they start. */
export type Overrides = Readonly<Record<string, boolean>>;

/** Group is one object's differences: the object's own, where it has one, and its parts'. */
export interface Group {
  key: string;
  kind: SchemaObjectKind;
  object: string;
  /** own is the difference of the object itself: a table to create or to drop. */
  own?: SchemaDifference;
  parts: SchemaDifference[];
}

const kindWords: Record<SchemaObjectKind, string> = {
  [SchemaObjectKind.UNSPECIFIED]: "object",
  [SchemaObjectKind.TABLE]: "table",
  [SchemaObjectKind.VIEW]: "view",
  [SchemaObjectKind.SEQUENCE]: "sequence",
  [SchemaObjectKind.ENUM]: "enum type",
  [SchemaObjectKind.FUNCTION]: "function",
  [SchemaObjectKind.PROCEDURE]: "procedure",
  [SchemaObjectKind.PACKAGE]: "package",
};

export function kindWord(kind: SchemaObjectKind): string {
  return kindWords[kind];
}

const actionWords: Record<DifferenceAction, string> = {
  [DifferenceAction.UNSPECIFIED]: "Change",
  [DifferenceAction.ADD]: "Add",
  [DifferenceAction.CHANGE]: "Change",
  [DifferenceAction.DROP]: "Drop",
  [DifferenceAction.RENAME]: "Rename",
};

/** actionWord is what a difference does to the target, as a word: its mark is never the only thing that says it. */
export function actionWord(action: DifferenceAction): string {
  return actionWords[action];
}

/** KINDS are what a part is, where that is more than one word. */
const KINDS = [
  "comment on column",
  "exclusion constraint",
  "foreign key",
  "primary key",
  "unique key",
];

/**
 * partOf reads a difference's part, "column email" or "foreign key orders_customer_fkey", as what it is and its
 * name. A part that is one word, "query", is what it is, with no name.
 */
export function partOf(part: string): { kind: string; name: string } {
  const kind = KINDS.find((k) => part === k || part.startsWith(`${k} `));
  const cut = kind === undefined ? part.indexOf(" ") : kind.length;
  return cut < 0
    ? { kind: part, name: "" }
    : { kind: part.slice(0, cut), name: part.slice(cut + 1) };
}

/**
 * grouped files the differences under their objects, tables first, then views, sequences, and functions, each by name: the
 * response's own order is the order they are applied in, which is not the order they are read in. An object's
 * differences keep that order.
 */
export function grouped(differences: readonly SchemaDifference[]): Group[] {
  const groups = new Map<string, Group>();
  for (const d of differences) {
    const key = `${d.objectKind}:${d.object}`;
    const group = groups.get(key) ?? { key, kind: d.objectKind, object: d.object, parts: [] };
    if (d.part === "" && group.own === undefined) {
      group.own = d;
    } else {
      group.parts.push(d);
    }
    groups.set(key, group);
  }
  // An unspecified kind is one a later server names: it goes last.
  const rank = (kind: SchemaObjectKind) =>
    kind === SchemaObjectKind.UNSPECIFIED ? Infinity : kind;
  return [...groups.values()].sort(
    (a, b) => rank(a.kind) - rank(b.kind) || a.object.localeCompare(b.object),
  );
}

/** all are a group's differences, the object's own first. */
export function all(group: Group): SchemaDifference[] {
  return group.own ? [group.own, ...group.parts] : group.parts;
}

/** appliable is a difference the app can apply: one without a change is made by hand, for the reason it gives. */
export function appliable(d: SchemaDifference): boolean {
  return d.change !== undefined;
}

/** isChecked is whether a difference's box is ticked: as the customer left it, else on unless it is destructive. */
export function isChecked(d: SchemaDifference, overrides: Overrides): boolean {
  return appliable(d) && (overrides[d.id] ?? !d.destructive);
}

/** chosen are the ticked differences, in the response's order, which is the order to send them in. */
export function chosen(
  differences: readonly SchemaDifference[],
  overrides: Overrides,
): SchemaDifference[] {
  return differences.filter((d) => isChecked(d, overrides));
}

/** changesOf are the changes that apply differences. */
export function changesOf(differences: readonly SchemaDifference[]): SchemaChange[] {
  return differences.flatMap((d) => (d.change ? [d.change] : []));
}

/**
 * ticked is what a box over several differences shows: all of those the app can apply ticked, some, or none, and
 * off where it can apply none of them.
 */
export function ticked(
  differences: readonly SchemaDifference[],
  overrides: Overrides,
): "all" | "some" | "none" | "off" {
  const able = differences.filter(appliable);
  const on = able.filter((d) => isChecked(d, overrides)).length;
  if (able.length === 0) {
    return "off";
  }
  return on === 0 ? "none" : on === able.length ? "all" : "some";
}

/**
 * setAll turns the boxes of the differences the app can apply on or off. Turned on with `safe`, the destructive
 * ones are left as they are: ticking everything never ticks a drop.
 */
export function setAll(
  differences: readonly SchemaDifference[],
  overrides: Overrides,
  on: boolean,
  safe = false,
): Overrides {
  const next = { ...overrides };
  for (const d of differences) {
    if (appliable(d) && !(on && safe && d.destructive)) {
      next[d.id] = on;
    }
  }
  return next;
}

/**
 * finds is a filter's test of a text: every word of the needle is in it, whatever its case. A needle of no words
 * finds everything.
 */
export function finds(needle: string): (text: string) => boolean {
  const words = needle.trim().toLowerCase().split(/\s+/).filter(Boolean);
  return (text) => {
    const lower = text.toLowerCase();
    return words.every((word) => lower.includes(word));
  };
}

/** matching are the differences a filter's words find, in an object's name, a part's, or either side's text. */
export function matching(
  differences: readonly SchemaDifference[],
  needle: string,
): SchemaDifference[] {
  const found = finds(needle);
  return differences.filter((d) =>
    found(
      [
        kindWord(d.objectKind),
        d.object,
        d.part,
        d.sourceText,
        d.targetText,
        actionWord(d.action),
      ].join(" "),
    ),
  );
}

/** droppedTables are the tables the differences drop, each with every row in it. */
export function droppedTables(differences: readonly SchemaDifference[]): string[] {
  return differences.flatMap((d) =>
    d.change?.change.case === "dropTable" ? [d.change.change.value] : [],
  );
}

/** makesRoutine is a difference whose change makes a function, a procedure, or a package the target lacks. */
export function makesRoutine(d: SchemaDifference): boolean {
  return d.change?.change.case === "createRoutine";
}

/** changesRoutine is a change of a routine the target has: some databases replace one only by dropping it. */
export function changesRoutine(d: SchemaDifference): boolean {
  return d.change?.change.case === "replaceRoutine";
}

/** replacesKey is a key, a check, or an index that is dropped and made again. */
export function replacesKey(d: SchemaDifference): boolean {
  const change = d.change?.change;
  return (
    change?.case === "alterTable" &&
    change.value.changes.some(
      (c) => c.change.case === "dropConstraint" || c.change.case === "dropIndex",
    ) &&
    change.value.changes.some(
      (c) => c.change.case === "addConstraint" || c.change.case === "addIndex",
    )
  );
}

/** remakes is a change that drops a routine and makes it again: another result, or another argument's name. */
export function remakes(d: SchemaDifference): boolean {
  return d.change?.change.case === "replaceRoutine" && d.change.change.value.remake;
}

/** described names a difference in a few words: "table orders", "column email of table users". */
export function described(d: SchemaDifference): string {
  const object = `${kindWord(d.objectKind)} ${d.object}`;
  return d.part === "" ? object : `${d.part} of ${object}`;
}

/**
 * SHORT is the longest text of a difference shown on its own row: a type, a default, an index's definition. A
 * longer one, a table's columns or a view's query, is shown on request.
 */
const SHORT = 72;

/** inline reports whether both sides' text fits on a difference's row. */
export function inline(d: SchemaDifference): boolean {
  return [d.sourceText, d.targetText].every((text) => text.length <= SHORT && !text.includes("\n"));
}

/** byHand counts the differences the app leaves to be made by hand, for the tab's head. */
export function byHand(differences: readonly SchemaDifference[]): number {
  return differences.filter((d) => !appliable(d)).length;
}
