import type { MessageInitShape } from "@bufbuild/protobuf";

import type { DataColumn, DataTable, DataTableSpecSchema } from "~/gen/dbselect/v1/data_compare_pb";
import { countOf } from "~/lib/text";
import { finds } from "./model";

/** Spec is one pair of tables as a compare is asked for it. */
export type Spec = MessageInitShape<typeof DataTableSpecSchema>;

/** ColumnPair is a source column paired by hand with a target column of another name. */
interface ColumnPair {
  source: string;
  target: string;
}

/** Rule is how a column of two files is compared: its numbers are kept as they are typed. */
export interface Rule {
  numbers: string;
  seconds: string;
  ignoreCase: boolean;
  trimSpace: boolean;
}

export const NO_RULE: Rule = { numbers: "", seconds: "", ignoreCase: false, trimSpace: false };

/**
 * Narrow is how the customer narrowed one pair of tables: the columns left out, the key's columns, a condition
 * for each side's rows, and the columns and the table paired by hand.
 */
export interface Narrow {
  /** source is the pair's table of the source: a spec names both tables. */
  source: string;
  /** byHand is a source table the customer picked, where pairing by name gave another, or none. */
  byHand: boolean;
  /** leftOut and key are the target's names. An empty key takes the one both tables have. */
  leftOut: readonly string[];
  key: readonly string[];
  columns: readonly ColumnPair[];
  sourceWhere: string;
  targetWhere: string;
  /** wholeRows compares with no key, and rules are how the columns are compared, by the target's names. */
  wholeRows: boolean;
  rules: Readonly<Record<string, Rule>>;
  /** overwrite writes the edits of an exported file over rows the database changed since the export. */
  overwrite: boolean;
}

const unnarrowed = {
  byHand: false,
  leftOut: [],
  key: [],
  columns: [],
  sourceWhere: "",
  targetWhere: "",
  wholeRows: false,
  rules: {},
  overwrite: false,
} as const;

/** Narrowing is every narrowed pair, by its table of the target. */
export type Narrowing = Readonly<Record<string, Narrow>>;

/** narrowOf is a pair's narrowing, or none of it. */
export function narrowOf(narrowing: Narrowing, table: DataTable): Narrow {
  return narrowing[table.target] ?? { source: table.source, ...unnarrowed };
}

/** pairs reports a narrowing that changes how the tables or their columns pair, which a listing must be told. */
function pairs(n: Narrow): boolean {
  return (
    n.byHand || n.wholeRows || n.leftOut.length > 0 || n.key.length > 0 || n.columns.length > 0
  );
}

/** narrowed is the narrowing with a pair's changed. A pair narrowed by nothing is not kept. */
export function narrowed(
  narrowing: Narrowing,
  table: DataTable,
  change: Partial<Narrow>,
): Narrowing {
  const next = { ...narrowOf(narrowing, table), ...change };
  const { [table.target]: _, ...rest } = narrowing;
  return pairs(next) ||
    next.sourceWhere !== "" ||
    next.targetWhere !== "" ||
    next.overwrite ||
    Object.keys(next.rules).length > 0
    ? { ...rest, [table.target]: next }
    : rest;
}

/**
 * paired is the narrowing with a target's table compared with a source's table of another name. The pair starts
 * unnarrowed, since its columns are another table's, and a pair that held that source table lets go of it: a
 * table is paired with one other alone.
 */
export function paired(narrowing: Narrowing, target: string, source: string): Narrowing {
  const rest = Object.fromEntries(
    Object.entries(narrowing).filter(([name, n]) => name !== target && n.source !== source),
  );
  return { ...rest, [target]: { ...unnarrowed, source, byHand: true } };
}

/** unpaired is the narrowing without a pair's: its table is paired by name again. */
export function unpaired(narrowing: Narrowing, target: string): Narrowing {
  const { [target]: _, ...rest } = narrowing;
  return rest;
}

/**
 * listSpecs are the pairs a listing is asked with: those whose narrowing changes how tables and columns pair. A
 * condition changes nothing a listing says, so typing one asks the server nothing.
 */
export function listSpecs(narrowing: Narrowing): Spec[] {
  return Object.entries(narrowing)
    .filter(([, n]) => pairs(n))
    .map(([target, n]) => ({
      source: n.source,
      target,
      columns: [...n.columns],
      leftOut: [...n.leftOut],
      key: n.wholeRows ? [] : [...n.key],
      wholeRows: n.wholeRows,
    }));
}

/** within is a distance as it was typed, or nothing where it is none. */
function within(text: string): number | undefined {
  const n = Number(text);
  return text.trim() === "" || !Number.isFinite(n) || n < 0 ? undefined : n;
}

/** rulesOf are the rules a compare is asked with. A column that names a row, or is of one, has no distance. */
export function rulesOf(table: DataTable, n: Narrow): NonNullable<Spec["rules"]> {
  const compared = new Set(comparedColumns(table).map((c) => c.target));
  return Object.entries(n.rules)
    .filter(([target]) => compared.has(target))
    .map(([target, rule]) => {
      const near = !n.wholeRows && !table.key.includes(target);
      return {
        target,
        numbersWithin: near ? within(rule.numbers) : undefined,
        secondsWithin: near ? within(rule.seconds) : undefined,
        ignoreCase: rule.ignoreCase,
        trimSpace: rule.trimSpace,
      };
    });
}

/** Pair is a listed pair of tables as the screen draws it. */
export interface Pair {
  table: DataTable;
  /** id names the pair in the list: the target's table, or the source's where the target has none. */
  id: string;
  /** why says why the pair is not compared; empty where it is. */
  why: string;
}

/** pairId names a pair in the list: the target's table, or the source's where the target has none. */
export function pairId(table: DataTable): string {
  return table.target === "" ? `source ${table.source}` : table.target;
}

/**
 * pairsOf are a listing's pairs. Within one schema a table is paired with itself, which would read it twice to
 * find nothing: such a pair is compared only once it is paired with another table.
 */
export function pairsOf(tables: readonly DataTable[], oneSchema: boolean): Pair[] {
  return tables.map((table) => ({
    table,
    id: pairId(table),
    why:
      table.reason ||
      (oneSchema && table.source === table.target
        ? "this is one table on both sides: pair it with another table to compare the two"
        : ""),
  }));
}

/** pairName is a pair as it is named: its table, or the source's and the target's where their names differ. */
export function pairName(table: DataTable): string {
  if (table.source === table.target || table.source === "") {
    return table.target;
  }
  return table.target === "" ? table.source : `${table.source} → ${table.target}`;
}

/** Included are the pairs the customer has turned on or off, by id: the rest are compared where they can be. */
export type Included = Readonly<Record<string, boolean>>;

/** isIncluded reports a pair a compare would read. */
export function isIncluded(pair: Pair, included: Included): boolean {
  return pair.why === "" && (included[pair.id] ?? true);
}

/** setIncluded turns the pairs that can be compared on or off. */
export function setIncluded(pairs: readonly Pair[], included: Included, on: boolean): Included {
  const next = { ...included };
  for (const pair of pairs) {
    if (pair.why === "") {
      next[pair.id] = on;
    }
  }
  return next;
}

/** shownPairs are the pairs a filter's words find in either table's name. */
export function shownPairs(pairs: readonly Pair[], needle: string): Pair[] {
  const found = finds(needle);
  return pairs.filter((pair) => found(`${pair.table.source} ${pair.table.target}`));
}

/**
 * scoped are the pairs of one target table, where the compare is of one table alone: the one of that name, else the
 * one alike in all but its case, as tables are paired.
 */
export function scoped(tables: readonly DataTable[], table: string | undefined): DataTable[] {
  if (table === undefined) {
    return [...tables];
  }
  const named = tables.filter((t) => t.target === table);
  const alike = tables.filter((t) => t.target.toLowerCase() === table.toLowerCase());
  return named.length === 0 && alike.length === 1 ? alike : named;
}

/** compareSpecs are the pairs a compare is asked for: each one included, with its narrowing. */
export function compareSpecs(
  pairs: readonly Pair[],
  narrowing: Narrowing,
  included: Included,
): Spec[] {
  return pairs
    .filter((pair) => isIncluded(pair, included))
    .map(({ table }) => {
      const n = narrowOf(narrowing, table);
      return {
        source: table.source,
        target: table.target,
        columns: [...n.columns],
        leftOut: [...n.leftOut],
        key: n.wholeRows ? [] : [...n.key],
        wholeRows: n.wholeRows,
        rules: rulesOf(table, n),
        sourceWhere: n.sourceWhere.trim(),
        targetWhere: n.targetWhere.trim(),
        overwriteChanged: n.overwrite,
      };
    });
}

/** rowsToRead is the planners' estimate of the rows a compare of the pairs reads, or nothing where none gave one. */
export function rowsToRead(tables: readonly DataTable[]): number | undefined {
  const known = tables.flatMap((t) => [t.sourceRows, t.targetRows]).filter((rows) => rows >= 0);
  return known.length === 0 ? undefined : Math.round(known.reduce((sum, rows) => sum + rows, 0));
}

/** comparedColumns are the pairs of columns a difference's values stand for, in their order. */
export function comparedColumns(table: DataTable): DataColumn[] {
  return table.columns.filter((c) => c.reason === "");
}

/** notCompared are the columns a compare leaves out for a reason of its own, not the customer's. */
export function notCompared(table: DataTable): DataColumn[] {
  return table.columns.filter((c) => c.reason !== "" && !c.leftOut);
}

/** factsOf says what a pair's narrowing holds in a few words each, for a fold that is shut. */
export function factsOf(n: Narrow): string[] {
  return [
    n.leftOut.length > 0 ? `${countOf(n.leftOut.length, "column")} left out` : "",
    n.wholeRows ? "whole rows" : n.key.length > 0 ? `key ${n.key.join(", ")}` : "",
    n.columns.length > 0 ? `${countOf(n.columns.length, "column")} paired by hand` : "",
    Object.keys(n.rules).length > 0
      ? `${countOf(Object.keys(n.rules).length, "column")} by a rule`
      : "",
    n.sourceWhere.trim() !== "" ? "source WHERE" : "",
    n.targetWhere.trim() !== "" ? "target WHERE" : "",
    n.overwrite ? "the file wins" : "",
  ].filter((fact) => fact !== "");
}
