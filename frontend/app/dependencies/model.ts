import type { MessageInitShape } from "@bufbuild/protobuf";

import {
  type BlockingView,
  type ChangeDependents,
  type Dependency,
  DependencyDirection,
  DependencyEffect,
  DependencyEvidence,
  DependencyKind,
  type DependencyObject,
} from "~/gen/dbselect/v1/dependency_pb";
import type { SchemaChangeSchema } from "~/gen/dbselect/v1/schema_compare_pb";
import { countOf, listOf } from "~/lib/text";

const kindWords: Record<DependencyKind, string> = {
  [DependencyKind.UNSPECIFIED]: "object",
  [DependencyKind.TABLE]: "table",
  [DependencyKind.VIEW]: "view",
  [DependencyKind.MATERIALIZED_VIEW]: "materialized view",
  [DependencyKind.KEY]: "key",
  [DependencyKind.FOREIGN_KEY]: "foreign key",
  [DependencyKind.CHECK]: "check",
  [DependencyKind.INDEX]: "index",
  [DependencyKind.TRIGGER]: "trigger",
  [DependencyKind.GENERATED_COLUMN]: "generated column",
  [DependencyKind.FUNCTION]: "function",
  [DependencyKind.PROCEDURE]: "procedure",
  [DependencyKind.PACKAGE]: "package",
  [DependencyKind.EVENT]: "event",
  [DependencyKind.SEQUENCE]: "sequence",
  [DependencyKind.TYPE]: "type",
  [DependencyKind.OTHER]: "object",
};

/** Named is what tells one object from another. */
export type Named = Pick<DependencyObject, "kind" | "schema" | "name" | "table" | "id" | "type">;

/** kindWord is what an object is, in the database's own word where it is none of the kinds the app draws. */
export function kindWord(object: Named): string {
  return (object.kind === DependencyKind.OTHER && object.type) || kindWords[object.kind];
}

function plural(word: string): string {
  if (/[^aeiou]y$/.test(word)) {
    return `${word.slice(0, -1)}ies`;
  }
  return /(x|s|ch)$/.test(word) ? `${word}es` : `${word}s`;
}

/** countedKinds counts objects by their kind, in the order they come: "2 foreign keys", "1 view". */
export function countedKinds(objects: readonly Named[]): string[] {
  const counts = new Map<string, number>();
  for (const object of objects) {
    counts.set(kindWord(object), (counts.get(kindWord(object)) ?? 0) + 1);
  }
  return [...counts].map(([word, n]) => countOf(n, word, plural(word)));
}

/** objectKey tells one object from every other of its database. Only the database's own kinds have a type to tell. */
export function objectKey(o: Named): string {
  const type = o.kind === DependencyKind.OTHER ? o.type : "";
  return JSON.stringify([o.kind, type, o.schema, o.table, o.name, o.id]);
}

/** isAbove reports whether an object is already on the path to it, which would go round for ever. */
export function isAbove(path: readonly Named[], object: Named): boolean {
  const key = objectKey(object);
  return path.some((above) => objectKey(above) === key);
}

/** levels are the kinds that have a list of their own to open. */
const levels = new Set([
  DependencyKind.TABLE,
  DependencyKind.VIEW,
  DependencyKind.MATERIALIZED_VIEW,
  DependencyKind.FUNCTION,
  DependencyKind.PROCEDURE,
  DependencyKind.PACKAGE,
  DependencyKind.SEQUENCE,
  DependencyKind.TYPE,
]);

/** opensLevel is an object that opens to a list of its own. Nothing uses a trigger or an event, which use much. */
export function opensLevel(object: Named, direction: DependencyDirection): boolean {
  return (
    levels.has(object.kind) ||
    (direction === DependencyDirection.USES &&
      (object.kind === DependencyKind.TRIGGER || object.kind === DependencyKind.EVENT))
  );
}

/** named are the columns said beside an object, which a wide view would else bury. */
const NAMED = 4;

function columnsText(columns: readonly string[]): string {
  return columns.length > NAMED
    ? `${columns.slice(0, NAMED).join(", ")}, and ${columns.length - NAMED} more`
    : columns.join(", ");
}

/** Written is an object's name in its parts: the name itself, and the table it is on where that is not in it. */
export interface Written {
  name: string;
  /** on is the table a key, an index, or a trigger is on, where that is not the table asked about. */
  on: string;
}

/** written is an object's name as a row shows it. home is the table the list is of. */
export function written(object: Named, home?: Named): Written {
  const under = (name: string) => (object.schema === "" ? name : `${object.schema}.${name}`);
  if (object.kind === DependencyKind.GENERATED_COLUMN) {
    return { name: under(`${object.table}.${object.name}`), on: "" };
  }
  if (object.table === "") {
    return { name: under(object.name), on: "" };
  }
  const own = home?.schema === object.schema && (home.table || home.name) === object.table;
  return { name: object.name, on: own ? "" : under(object.table) };
}

/**
 * columnsOf says which columns are used, where the list does not say it already: of the object listed where that is
 * what is used, "public.orders.total", and else of the table the list is of, "uses total".
 */
export function columnsOf(
  d: Pick<Dependency, "columns">,
  direction: DependencyDirection,
  column: string,
): { after: string; uses: string } {
  if (d.columns.length === 0) {
    return { after: "", uses: "" };
  }
  if (direction === DependencyDirection.USES) {
    return {
      after: d.columns.length === 1 ? `.${d.columns[0]}` : ` (${columnsText(d.columns)})`,
      uses: "",
    };
  }
  const known = column !== "" && d.columns.length === 1 && d.columns[0] === column;
  return { after: "", uses: known ? "" : `uses ${columnsText(d.columns)}` };
}

/** marker finds names in a source as whole words, whatever their case: what the source is listed for. */
export function marker(names: readonly string[]): RegExp | undefined {
  const wanted = names.filter((name) => name !== "").map(escaped);
  return wanted.length === 0
    ? undefined
    : new RegExp(`(?<![\\p{L}\\p{N}_$])(?:${wanted.join("|")})(?![\\p{L}\\p{N}_$])`, "giu");
}

function escaped(name: string): string {
  return name.replace(/[.*+?^${}()|[\]\\/-]/g, "\\$&");
}

type Change = MessageInitShape<typeof SchemaChangeSchema>;

/** touches reports whether a change drops something or gives a column another type, so that what uses it matters. */
export function touches({ change }: Change): boolean {
  switch (change?.case) {
    case "dropTable":
    case "dropView":
    case "dropRoutine":
      return true;
    case "replaceRoutine":
      return Boolean(change.value.remake);
    case "alterTable":
      return (change.value.changes ?? []).some((part) => {
        switch (part.change?.case) {
          case "dropColumn":
          case "dropConstraint":
          case "dropIndex":
            return true;
          case "alterColumn":
            return Boolean(part.change.value.dataType);
        }
        return false;
      });
  }
  return false;
}

/** Touch is what uses the one thing a change drops or retypes, with the key its caller knows the change by. */
export interface Touch {
  key: string;
  change: ChangeDependents;
}

const listed = (change: ChangeDependents) =>
  (change.level?.dependencies ?? []).filter((d) => d.effect !== DependencyEffect.UNSPECIFIED);

/** distinct are what the changes touch, each once: a view may use two columns that are dropped. */
function distinct(found: readonly Dependency[], effects?: readonly DependencyEffect[]) {
  const each = new Map<string, Dependency>();
  for (const d of found) {
    if (d.object && (effects === undefined || effects.includes(d.effect))) {
      each.set(objectKey(d.object), d);
    }
  }
  return [...each.values()];
}

const everything = (all: readonly Touch[]) => all.flatMap((t) => listed(t.change));

/** touchedCount is how many things use what the changes drop or retype, a dropped table's own parts aside. */
export function touchedCount(all: readonly Touch[]): number {
  const counted = all.flatMap(({ change }) => {
    const whole = change.column === "" && change.object?.table === "";
    return listed(change).filter((d) => !(whole && isOwn(change, d)));
  });
  return distinct(counted).length;
}

/** brokenBy are what the changes leave in place to fail. */
export function brokenBy(all: readonly Touch[]): Dependency[] {
  return distinct(everything(all), [DependencyEffect.BREAKS]);
}

/** stoppedBy are what the database refuses the changes for. */
export function stoppedBy(all: readonly Touch[]): Dependency[] {
  return distinct(everything(all), [DependencyEffect.STOPS]);
}

/** isLoud is a change the database refuses or one that leaves something broken. */
export function isLoud(all: readonly Touch[]): boolean {
  return distinct(everything(all), [DependencyEffect.STOPS, DependencyEffect.BREAKS]).length > 0;
}

/** TouchGroup is what one change does to some of what uses it. */
export interface TouchGroup {
  title: string;
  danger: boolean;
  sentence: string;
  count: number;
  items: Dependency[];
  /** own are the dropped table's or column's own parts, which are said in one line so that they bury no view. */
  own: Dependency[];
}

const isDrop = (change: ChangeDependents) => change.dataType === "";

/** isOwn is a part of the table itself: a key, an index, or a check that goes with its column. */
function isOwn(change: ChangeDependents, d: Dependency): boolean {
  const home = change.object;
  return (
    isDrop(change) &&
    d.effect === DependencyEffect.GOES &&
    d.object !== undefined &&
    d.object.table !== "" &&
    d.object.schema === home?.schema &&
    d.object.table === (home.table || home.name)
  );
}

/** groupsOf files what uses a change's object by what becomes of it, the gravest first. */
export function groupsOf(change: ChangeDependents): TouchGroup[] {
  const what = isDrop(change) ? "drop" : "change";
  const all = listed(change);
  const group = (effect: DependencyEffect, title: string, danger: boolean, sentence: string) => {
    const found = all.filter((d) => d.effect === effect);
    return {
      title,
      danger,
      sentence,
      count: found.length,
      items: found.filter((d) => !isOwn(change, d)),
      own: found.filter((d) => isOwn(change, d)),
    };
  };
  return [
    group(
      DependencyEffect.STOPS,
      "Stops it",
      true,
      `The database refuses the ${what} while these exist.`,
    ),
    group(DependencyEffect.GOES, "Goes with it", false, "Dropped along with it."),
    group(
      DependencyEffect.BREAKS,
      "Left broken",
      true,
      "These stay, and fail the next time they are used.",
    ),
    group(
      DependencyEffect.UNKNOWN,
      "To check",
      false,
      "These stay. Whether they still work is not known.",
    ),
  ].filter((g) => g.count > 0);
}

/** changeHead is a change as a statement says it, to tell the blocks of several apart. */
export function changeHead(change: ChangeDependents): string {
  const name = change.object?.name ?? "";
  if (change.column !== "") {
    return isDrop(change)
      ? `DROP COLUMN ${change.column}`
      : `ALTER COLUMN ${change.column} TYPE ${change.dataType}`;
  }
  switch (change.object?.kind) {
    case DependencyKind.KEY:
    case DependencyKind.FOREIGN_KEY:
    case DependencyKind.CHECK:
      return `DROP CONSTRAINT ${name}`;
    case DependencyKind.INDEX:
      return `DROP INDEX ${name}`;
    case DependencyKind.VIEW:
      return `DROP VIEW ${name}`;
    case DependencyKind.MATERIALIZED_VIEW:
      return `DROP MATERIALIZED VIEW ${name}`;
    case DependencyKind.FUNCTION:
      return `DROP FUNCTION ${name}`;
    case DependencyKind.PROCEDURE:
      return `DROP PROCEDURE ${name}`;
    case DependencyKind.PACKAGE:
      return `DROP PACKAGE ${name}`;
  }
  return `DROP TABLE ${name}`;
}

/** touchedName is what a change drops or retypes, by its name: "orders", "orders.total". */
export function touchedName(change: ChangeDependents): string {
  const name = change.object?.name ?? "";
  return change.column === "" ? name : `${name}.${change.column}`;
}

/** callName is a dependent as a sentence names it: a routine by its call. */
export function callName(object: Named): string {
  return object.kind === DependencyKind.FUNCTION || object.kind === DependencyKind.PROCEDURE
    ? `${object.name}()`
    : object.name;
}

const runs = new Set([
  DependencyKind.FUNCTION,
  DependencyKind.PROCEDURE,
  DependencyKind.TRIGGER,
  DependencyKind.EVENT,
]);

/**
 * brokenRest is what a sentence says after the names of what is left broken: that they fail, and how that is known
 * where it was only read.
 */
export function brokenRest(broken: readonly Dependency[]): string {
  const one = broken.length === 1;
  const run = broken.every((d) => d.object !== undefined && runs.has(d.object.kind));
  const next = run ? (one ? "it runs" : "they run") : one ? "it is used" : "they are used";
  const said = `${one ? "stays, and fails" : "stay, and fail"} the next time ${next}.`;
  const read = broken.filter((d) => d.evidence === DependencyEvidence.NAMED).length;
  if (read === 0) {
    return said;
  }
  if (one) {
    return `${said} It was found by reading its source, which can be wrong.`;
  }
  const which =
    read < broken.length ? `${read} of them` : read === 2 ? "Both" : `All ${broken.length}`;
  return `${said} ${which} ${read === 1 ? "was" : "were"} found by reading ${read === 1 ? "its" : "their"} source, which can be wrong.`;
}

/** refusal is why the database will refuse to drop a table: "while 2 foreign keys reference orders". */
export function refusal(name: string, stops: readonly Dependency[]): string {
  const objects = stops.flatMap((d) => (d.object ? [d.object] : []));
  const keys = objects.filter((o) => o.kind === DependencyKind.FOREIGN_KEY);
  const others = objects.filter((o) => o.kind !== DependencyKind.FOREIGN_KEY);
  const said = [
    ...(keys.length > 0
      ? [`${countedKinds(keys).join("")} ${keys.length === 1 ? "references" : "reference"} ${name}`]
      : []),
    ...(others.length > 0
      ? [
          `${listOf(countedKinds(others))} ${others.length === 1 ? "uses" : "use"} ${keys.length > 0 ? "it" : name}`,
        ]
      : []),
  ];
  return `The database will refuse this drop while ${said.join(" and ")}.`;
}

const viewKey = (v: { schema: string; name: string }) => JSON.stringify([v.schema, v.name]);

/** viewsInTheWay are the views the type changes are refused for, each once. */
export function viewsInTheWay(all: readonly Touch[]): BlockingView[] {
  const views = new Map(all.flatMap((t) => t.change.views).map((v) => [viewKey(v), v]));
  return [...views.values()];
}

/** viewsKey names a set of views, so that a consent to remake them is never one to remake others. */
export function viewsKey(views: readonly BlockingView[]): string {
  return views.map(viewKey).sort().join();
}
