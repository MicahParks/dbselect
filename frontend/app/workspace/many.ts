import { create } from "@bufbuild/protobuf";

import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import {
  type CellClass,
  ResultColumnSchema,
  TypeCategory,
  type QueryError,
  type ResultColumn,
} from "~/gen/dbselect/v1/result_pb";
import { StoredRows, type ResultRows, type Value } from "~/grid/result-rows";
import { label } from "~/lib/session";
import { countOf, formatCount, listOf } from "~/lib/text";
import type { DatabaseRef } from "./store";

/** OWN is the tab's own connection, on its own database. */
export const OWN: DatabaseRef = { connection: "", database: "" };

export function keyOf({ connection, database }: DatabaseRef): string {
  return JSON.stringify([connection, database]);
}

export function isOwn(ref: DatabaseRef): boolean {
  return ref.connection === "" && ref.database === "";
}

/** onMany are the databases a tab runs on, or undefined where it runs on its own alone. */
export function onMany(on: DatabaseRef[] | undefined): DatabaseRef[] | undefined {
  return on && on.some((ref) => !isOwn(ref)) ? on : undefined;
}

/**
 * namesOf are the databases' names, no two alike: a connection's own, or a database's of the tab's server, which
 * says its server where a connection bears its name.
 */
export function namesOf(on: DatabaseRef[], connection: Connection): string[] {
  const taken = new Set(
    on.flatMap((r) => (r.connection !== "" ? [r.connection] : isOwn(r) ? [label(connection)] : [])),
  );
  return on.map((r) => {
    if (r.connection !== "") {
      return r.database === "" ? r.connection : `${r.database} @ ${r.connection}`;
    }
    if (r.database === "") {
      return label(connection);
    }
    return taken.has(r.database) ? `${r.database} @ ${connection.host}` : r.database;
  });
}

/** Named is a database of a run by the name and the color it is shown in. */
export interface Named {
  ref: DatabaseRef;
  name: string;
  color: string;
}

/** AnswerState is how far a database of a run is. "asking" is one whose password is being asked for. */
export type AnswerState =
  "waiting" | "asking" | "running" | "done" | "failed" | "not-run" | "cancelled";

/** Answer is one database of a run and what came of it. */
export interface Answer extends Named {
  state: AnswerState;
  columns: ResultColumn[];
  /** rows are kept until the database fails: the ones a failure left are part of no answer. */
  rows?: ResultRows;
  /** cut is a result of more rows than the database's share of the run's. */
  cut: boolean;
  durationMs: bigint;
  error?: QueryError;
}

/** lacking are the answers that Run the failed again runs on. */
export function lacking(answers: Answer[]): Answer[] {
  return answers.filter((a) => ["failed", "not-run", "cancelled"].includes(a.state));
}

/** ManyColumn is a column of a run's one grid: every database's column of its name, the second of a name apart. */
export interface ManyColumn {
  column: ResultColumn;
  /** lacks are the names of the databases that answered without it. */
  lacks: string[];
  /** mixed is a column of one kind of value on one database and another on the next: shown and sorted as text. */
  mixed: boolean;
}

export interface Merged {
  columns: ManyColumn[];
  /** places are, for each answer, where each merged column is among its own; -1 is a column it lacks. */
  places: number[][];
}

/** mergeColumns lines the answers' columns up by name, in the order the databases were picked. */
export function mergeColumns(answers: Answer[]): Merged {
  const found = new Map<string, { columns: (ResultColumn | undefined)[]; at: number[] }>();
  answers.forEach((answer, i) => {
    const seen = new Map<string, number>();
    answer.columns.forEach((column, at) => {
      const nth = seen.get(column.name) ?? 0;
      seen.set(column.name, nth + 1);
      const key = JSON.stringify([column.name, nth]);
      const entry = found.get(key) ?? { columns: [], at: [] };
      entry.columns[i] = column;
      entry.at[i] = at;
      found.set(key, entry);
    });
  });
  const merged = [...found.values()];
  return {
    columns: merged.map(({ columns }) => {
      const held = columns.filter((c) => c !== undefined);
      const first = held[0]!;
      const mixed = held.some((c) => c.category !== first.category);
      const types = [...new Set(held.map((c) => c.dataType))];
      return {
        column:
          types.length === 1 && !mixed
            ? first
            : create(ResultColumnSchema, {
                name: first.name,
                dataType: types.join(" | "),
                category: mixed ? TypeCategory.TEXT : first.category,
              }),
        lacks: answers.flatMap((a, i) => (a.columns.length > 0 && !columns[i] ? [a.name] : [])),
        mixed,
      };
    }),
    places: answers.map((_, i) => merged.map(({ at }) => at[i] ?? -1)),
  };
}

/** sameColumns reports two merges that draw one head. */
export function sameColumns(a: ManyColumn[], b: ManyColumn[]): boolean {
  const drawn = ({ column, lacks, mixed }: ManyColumn) =>
    JSON.stringify([column.name, column.dataType, column.category, lacks, mixed]);
  return a.length === b.length && a.every((column, i) => drawn(column) === drawn(b[i]!));
}

/**
 * ManyRows is the answers' rows as one result's, each database's together in the order they were picked, its name
 * the first column. It holds none itself: take reads how many each answer has by now.
 */
export class ManyRows extends StoredRows {
  override readonly moves = true;
  protected override readonly lacking = "no column";
  length = 0;
  private parts: { name: string; rows: ResultRows; places: number[]; start: number }[] = [];

  constructor(answers: Answer[], merged: Merged) {
    super(merged.columns.length + 1);
    this.hold(answers, merged);
  }

  /** hold takes another answer's rows among the ones held, of the same columns. */
  hold(answers: Answer[], { places }: Merged): void {
    this.parts = answers.flatMap(({ name, rows }, i) =>
      rows ? [{ name, rows, places: places[i]!, start: 0 }] : [],
    );
    this.take();
  }

  take(): number {
    let length = 0;
    for (const part of this.parts) {
      part.start = length;
      length += part.rows.length;
    }
    if (length !== this.length) {
      this.sorted = undefined;
    }
    this.length = length;
    return length;
  }

  value(row: number, col: number): Value {
    const at = this.placeOf(row, col);
    return at && (col === 0 ? at.part.name : at.part.rows.value(at.row, at.col));
  }

  classOf(row: number, col: number): CellClass | undefined {
    const at = col === 0 ? undefined : this.placeOf(row, col);
    return at?.part.rows.classOf(at.row, at.col);
  }

  inexactOf(row: number, col: number): string | undefined {
    const at = col === 0 ? undefined : this.placeOf(row, col);
    return at?.part.rows.inexactOf(at.row, at.col);
  }

  /** placeOf is where a cell is among the answers' own, undefined for a column that its answer lacks. */
  private placeOf(row: number, col: number) {
    let low = 0;
    let high = this.parts.length - 1;
    while (low < high) {
      const middle = (low + high + 1) >> 1;
      if (this.parts[middle]!.start <= row) {
        low = middle;
      } else {
        high = middle - 1;
      }
    }
    const part = this.parts[low];
    if (!part || row < 0 || row >= this.length) {
      return undefined;
    }
    const place = col === 0 ? 0 : part.places[col - 1]!;
    return place < 0 ? undefined : { part, row: row - part.start, col: place };
  }
}

/** DATABASE names the first column of a run's grid and of every file of its rows. */
export const DATABASE = "Database";

/** fileColumns are the columns as a file of the rows names them: no two alike, since a JSON object keeps one of a name. */
export function fileColumns(columns: ManyColumn[]): ResultColumn[] {
  const taken = new Set<string>();
  const all = [create(ResultColumnSchema, { name: DATABASE, category: TypeCategory.TEXT })];
  return [...all, ...columns.map((c) => c.column)].map((column) => {
    let { name } = column;
    for (let n = 2; taken.has(name); n++) {
      name = `${column.name} (${n})`;
    }
    taken.add(name);
    return name === column.name ? column : create(ResultColumnSchema, { ...column, name });
  });
}

/** headOf is a column's name with what is true of it over all the databases. */
export function headOf({ column, lacks, mixed }: ManyColumn): string {
  return [
    column.name,
    lacks.length > 0 && `not in ${formatCount(lacks.length)}`,
    mixed && "mixed types",
  ]
    .filter(Boolean)
    .join(" · ");
}

export function answered(answers: Answer[]): number {
  return answers.filter((a) => a.state === "done").length;
}

/** answeredOf says how many of a run's databases answered: "9 of 12 databases". */
export function answeredOf(answers: Answer[]): string {
  return `${formatCount(answered(answers))} of ${countOf(answers.length, "database")}`;
}

/** NAMED is how many databases a notice names; the rest are counted. */
const NAMED = 5;

/** missingFrom says which databases a file of the rows is without, or "" where it holds every one's whole answer. */
export function missingFrom(answers: Answer[]): string {
  const said: string[] = [];
  const missing = answers.filter((a) => a.state !== "done").map((a) => a.name);
  if (missing.length > 0) {
    const names =
      missing.length > NAMED
        ? [...missing.slice(0, NAMED), `${formatCount(missing.length - NAMED)} more`]
        : missing;
    said.push(
      `Exported the rows of ${answeredOf(answers)}.`,
      `${listOf(names)} ${missing.length === 1 ? "is" : "are"} not in the file.`,
    );
  }
  const cut = answers.filter((a) => a.state === "done" && a.cut).length;
  if (cut > 0) {
    said.push(`${countOf(cut, "database")} had more rows than the file holds.`);
  }
  return said.join(" ");
}

/** answerText is a database's state in words, as its row of the list says it. */
export function answerText(answer: Answer, took: (ms: bigint) => string): string {
  switch (answer.state) {
    case "waiting":
      return "waiting";
    case "asking":
      return "waiting for its password";
    case "running":
      return "running";
    case "done":
      return answer.cut
        ? `first ${formatCount(answer.rows?.length ?? 0)} of more`
        : `${countOf(answer.rows?.length ?? 0, "row")} · ${took(answer.durationMs)}`;
    case "failed":
      return "failed";
    case "not-run":
      return "not run";
    case "cancelled":
      return "cancelled";
  }
}
