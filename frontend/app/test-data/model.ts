import type { MessageInitShape } from "@bufbuild/protobuf";

import {
  TestDataSettings,
  type TestDataColumn,
  type TestDataGenerator,
  type TestDataGeneratorInfo,
  type TestDataParents,
  type TestDataPlan,
  type TestDataProblem,
  type TestDataRecipeSchema,
  type TestDataSpread,
  type TestDataTable,
} from "~/gen/dbselect/v1/test_data_pb";
import type { Cell } from "~/gen/dbselect/v1/result_pb";
import { formatCount } from "~/lib/text";

/** ROWS is how many rows a table is given until it is told otherwise. */
export const ROWS = 100;

/** MANY is the rows past which one transaction is worth a word. */
export const MANY = 1_000_000;

/** Generator is what makes a column's values, with each setting it was given. */
export interface Generator {
  id: string;
  value?: string;
  choices?: { value: string; weight: number }[];
  from?: string;
  to?: string;
  lastDays?: number;
  spread?: TestDataSpread;
  start?: string;
  step?: string;
  pattern?: string;
  minWords?: number;
  maxWords?: number;
  table?: string;
  column?: string;
  parents?: TestDataParents;
  follows?: string[];
}

/** ColumnEdit is what was chosen by hand for a column: what is unset is the plan's guess. */
export interface ColumnEdit {
  generator?: Generator;
  nullPercent?: number;
}

/** PerParent counts a table's rows by those of a table it points at. */
export interface PerParent {
  foreignKey: string;
  from: number;
  to: number;
}

/** TableEdit is a table of the recipe. One left out keeps what was chosen for it. */
export interface TableEdit {
  leftOut?: boolean;
  rows?: number;
  perParent?: PerParent;
  columns?: Readonly<Record<string, ColumnEdit>>;
}

/**
 * Recipe is what the customer chose, kept with the tab as text: a table and a column by its name, so one still fits
 * once the schema has changed around it.
 */
export interface Recipe {
  seed: string;
  today: string;
  tables: Readonly<Record<string, TableEdit>>;
}

const SEED = "abcdefghjkmnpqrstuvwxyz23456789";

/** newSeed is six characters that are told apart when read aloud. */
export function newSeed(): string {
  return [...crypto.getRandomValues(new Uint8Array(6))].map((n) => SEED[n % SEED.length]).join("");
}

/** readRecipe is the recipe a tab's text holds, or undefined where it holds none this version reads. */
export function readRecipe(text: string | undefined): Recipe | undefined {
  try {
    const found = JSON.parse(text ?? "") as Partial<Recipe> | null;
    return typeof found?.seed === "string" &&
      typeof found.today === "string" &&
      typeof found.tables === "object" &&
      found.tables !== null
      ? { seed: found.seed, today: found.today, tables: found.tables }
      : undefined;
  } catch {
    return undefined;
  }
}

/** isChecked reports a table the recipe fills. */
export function isChecked(recipe: Recipe, table: string): boolean {
  const edit = recipe.tables[table];
  return edit !== undefined && !edit.leftOut;
}

/** sent is a recipe as the server takes it. */
export function sent(recipe: Recipe): MessageInitShape<typeof TestDataRecipeSchema> {
  return {
    seed: recipe.seed,
    today: recipe.today,
    tables: Object.entries(recipe.tables).map(([table, edit]) => ({
      table,
      leftOut: edit.leftOut ?? false,
      count: edit.perParent
        ? { case: "perParent", value: edit.perParent }
        : { case: "rows", value: BigInt(edit.rows ?? ROWS) },
      columns: Object.entries(edit.columns ?? {}).map(([column, chosen]) => ({
        column,
        ...chosen,
      })),
    })),
  };
}

/** plain is a generator of the plan's as a recipe keeps one, to change a setting of. */
export function plain(generator: TestDataGenerator | undefined): Generator {
  if (!generator) {
    return { id: "" };
  }
  const { id, value, from, to, lastDays, spread, start, step, pattern } = generator;
  const { minWords, maxWords, table, column, parents, follows } = generator;
  return {
    id,
    value,
    choices: generator.choices.map((c) => ({ value: c.value, weight: c.weight })),
    from,
    to,
    lastDays,
    spread,
    start,
    step,
    pattern,
    minWords,
    maxWords,
    table,
    column,
    parents,
    follows: [...follows],
  };
}

/** withTable is the recipe with a change to one table of it. */
export function withTable(recipe: Recipe, table: string, change: Partial<TableEdit>): Recipe {
  return {
    ...recipe,
    tables: { ...recipe.tables, [table]: { ...recipe.tables[table], ...change } },
  };
}

/** withColumn is the recipe with one column's choice replaced; one that chooses nothing goes back to the guess. */
export function withColumn(
  recipe: Recipe,
  table: string,
  column: string,
  choice: ColumnEdit,
): Recipe {
  const { [column]: _, ...others } = recipe.tables[table]?.columns ?? {};
  const kept = choice.generator !== undefined || choice.nullPercent !== undefined;
  return withTable(recipe, table, { columns: kept ? { ...others, [column]: choice } : others });
}

/** withChecked is the recipe with tables filled or left out. */
export function withChecked(recipe: Recipe, tables: readonly string[], on: boolean): Recipe {
  return tables.reduce(
    (next, table) =>
      isChecked(next, table) === on
        ? next
        : withTable(next, table, { leftOut: !on, rows: next.tables[table]?.rows ?? ROWS }),
    recipe,
  );
}

/** withRows is the recipe with every checked table's count set, but for one its parent counts. */
export function withRows(recipe: Recipe, rows: number): Recipe {
  return Object.entries(recipe.tables).reduce(
    (next, [table, edit]) =>
      edit.leftOut || edit.perParent ? next : withTable(next, table, { rows }),
    recipe,
  );
}

/** guessed is the recipe with every choice of a column dropped, its counts and its seed kept. */
export function guessed(recipe: Recipe): Recipe {
  return {
    ...recipe,
    tables: Object.fromEntries(
      Object.entries(recipe.tables).map(([table, { columns: _, ...edit }]) => [table, edit]),
    ),
  };
}

/** yoursIn counts the columns of a table that were changed by hand. */
export function yoursIn(edit: TableEdit | undefined): number {
  return Object.keys(edit?.columns ?? {}).length;
}

/** yours counts the columns of a recipe that were changed by hand. */
export function yours(recipe: Recipe | undefined): number {
  return Object.values(recipe?.tables ?? {}).reduce((sum, edit) => sum + yoursIn(edit), 0);
}

/** Changed is how the schema differs from the one a plan was made of. */
export interface Changed {
  /** gone are the columns of the tables filled that are no longer there, and added those they have gained. */
  gone: number;
  added: number;
}

/**
 * fitted is a recipe on the tables a schema has now: a table or a column that is gone is dropped from it, and a table
 * that cannot be filled is left out.
 */
export function fitted(recipe: Recipe, tables: readonly TestDataTable[]): Recipe {
  const has = new Map(tables.map((t) => [t.name, t]));
  const kept = Object.entries(recipe.tables).flatMap(([name, edit]): [string, TableEdit][] => {
    const table = has.get(name);
    if (!table) {
      return [];
    }
    const columns = new Set(table.columns.map((c) => c.name));
    const { perParent, ...rest } = edit;
    const counted = perParent && table.parents.some((p) => p.foreignKey === perParent.foreignKey);
    return [
      [
        name,
        {
          ...rest,
          ...(counted ? { perParent } : {}),
          ...(table.refusal !== "" ? { leftOut: true } : {}),
          columns: Object.fromEntries(
            Object.entries(edit.columns ?? {}).filter(([column]) => columns.has(column)),
          ),
        },
      ],
    ];
  });
  return { ...recipe, tables: Object.fromEntries(kept) };
}

/** changedSince is how the tables a plan fills differ now, or undefined where they do not. */
export function changedSince(
  before: readonly TestDataTable[],
  now: readonly TestDataTable[],
): Changed | undefined {
  const filled = new Set(before.flatMap((t) => (t.filled ? [t.name] : [])));
  const names = (tables: readonly TestDataTable[]) =>
    new Set(
      tables
        .filter((t) => filled.has(t.name))
        .flatMap((t) => t.columns.map((c) => JSON.stringify([t.name, c.name]))),
    );
  const were = names(before);
  const are = names(now);
  const gone = [...were].filter((name) => !are.has(name)).length;
  const added = [...are].filter((name) => !were.has(name)).length;
  return gone + added === 0 ? undefined : { gone, added };
}

/** Blocked is a place of the plan that cannot be filled: a column, or a table's count where no column is named. */
interface Blocked {
  table: string;
  column: string;
}

/** blockedIn are the places of a table that cannot be filled, none where it is not to be filled. */
export function blockedIn(table: TestDataTable): Blocked[] {
  if (!table.filled) {
    return [];
  }
  return [
    ...(table.refusal !== "" || table.problem ? [{ table: table.name, column: "" }] : []),
    ...table.columns.flatMap((c) => (c.problem ? [{ table: table.name, column: c.name }] : [])),
  ];
}

export function blocked(plan: TestDataPlan | undefined): Blocked[] {
  return (plan?.tables ?? []).flatMap(blockedIn);
}

/** blockedWhy is why a plan with places that cannot be filled does not run. */
export function blockedWhy(places: readonly Blocked[]): string {
  const columns = places.filter((p) => p.column !== "").length;
  if (columns === places.length) {
    return columns === 1
      ? "1 column can't be filled. Change it or leave its table out."
      : `${formatCount(columns)} columns can't be filled. Change them or leave their tables out.`;
  }
  const tables = new Set(places.map((p) => p.table)).size;
  return tables === 1
    ? "1 table can't be filled as planned. Change it or leave it out."
    : `${formatCount(tables)} tables can't be filled as planned. Change them or leave them out.`;
}

/** Shown is a table as the filter leaves it, and the columns of it that are drawn. */
export interface Shown {
  table: TestDataTable;
  columns: readonly TestDataColumn[];
  /** found is a table a column of which answers the filter, so its fold is open. */
  found: boolean;
}

/**
 * shownOf are the tables a filter leaves: those it names, whole, and those with a column it names, that column alone.
 * look leaves what cannot be filled, holds a check that was not read, or was changed by hand.
 */
export function shownOf(
  tables: readonly TestDataTable[],
  recipe: Recipe,
  needle: string,
  look: boolean,
): Shown[] {
  const find = needle.trim().toLowerCase();
  return tables.flatMap((table): Shown[] => {
    const edit = recipe.tables[table.name];
    const looked = look
      ? table.columns.filter(
          (c) => (table.filled && c.problem) || edit?.columns?.[c.name] !== undefined,
        )
      : table.columns;
    const whole = table.filled && (table.problem !== undefined || table.unreadChecks.length > 0);
    if (look && looked.length === 0 && !whole) {
      return [];
    }
    if (find === "" || table.name.toLowerCase().includes(find)) {
      return [{ table, columns: looked, found: false }];
    }
    const named = looked.filter((c) => c.name.toLowerCase().includes(find));
    return named.length === 0 ? [] : [{ table, columns: named, found: true }];
  });
}

/** offered are the generators a column may take, its guess first. */
export function offered(
  generators: readonly TestDataGeneratorInfo[],
  column: TestDataColumn,
): TestDataGeneratorInfo[] {
  const guess = column.guess?.id;
  const suits = generators.filter((g) => {
    switch (g.id) {
      case guess:
        return true;
      case "default":
        return column.hasDefault;
      case "null":
        return column.nullable;
      case "key":
        return column.references !== "";
      default:
        return g.kinds.includes(column.kind);
    }
  });
  return suits.sort((a, b) => Number(b.id === guess) - Number(a.id === guess));
}

/** labelOf is what a generator is called on a column: a foreign key's by the table it points at. */
export function labelOf(info: TestDataGeneratorInfo, column: TestDataColumn): string {
  return info.id === "key" ? `Rows of ${column.references}` : info.label;
}

/** needsFilling reports a generator that makes nothing until a setting of it is filled in. */
export function needsFilling(settings: TestDataSettings): boolean {
  return [
    TestDataSettings.VALUE,
    TestDataSettings.CHOICES,
    TestDataSettings.PATTERN,
    TestDataSettings.COLUMN,
  ].includes(settings);
}

/** choicesText is a list of values as it is typed: one a line, a weight after a comma. */
export function choicesText(choices: Generator["choices"]): string {
  return (choices ?? [])
    .map((c) => (c.weight > 1 ? `${c.value}, ${c.weight}` : c.value))
    .join("\n");
}

/** choicesOf reads a list of values. What follows a line's last comma is a weight only where it is a whole number. */
export function choicesOf(text: string): { value: string; weight: number }[] {
  return text.split("\n").flatMap((line) => {
    if (line.trim() === "") {
      return [];
    }
    const weighed = /^(.*?)\s*,\s*([1-9]\d{0,5})\s*$/.exec(line);
    return [
      weighed ? { value: weighed[1]!, weight: Number(weighed[2]) } : { value: line, weight: 1 },
    ];
  });
}

/** samplesOf are the first values of a column, of the rows a fill would write. */
export function samplesOf(table: TestDataTable, column: TestDataColumn): Cell[] {
  const place = table.columns.indexOf(column);
  return table.sampleRows.slice(0, 3).flatMap((row) => row.cells[place] ?? []);
}

/** Total is what a plan adds. */
export interface Total {
  tables: number;
  rows: number;
  triggers: number;
  /** holding is how many of the tables hold rows already. */
  holding: number;
}

export function totalOf(plan: TestDataPlan | undefined): Total {
  return (plan?.tables ?? [])
    .filter((t) => t.filled)
    .reduce(
      (sum, t) => ({
        tables: sum.tables + 1,
        rows: sum.rows + Number(t.rows),
        triggers: sum.triggers + t.triggers.length,
        holding: sum.holding + (t.heldRows > 0n ? 1 : 0),
      }),
      { tables: 0, rows: 0, triggers: 0, holding: 0 },
    );
}

/** roughly is a count in words once it is long: "4.1 million". */
export function roughly(rows: number): string {
  for (const [size, word] of [
    [1e9, "billion"],
    [1e6, "million"],
  ] as const) {
    if (rows >= size) {
      return `${(rows / size).toFixed(1).replace(/\.0$/, "")} ${word}`;
    }
  }
  return formatCount(rows);
}

/** perText is how many rows each row of a parent is given: "3" or "0 to 10". */
export function perText({ from, to }: { from: number; to: number }): string {
  return from === to ? formatCount(from) : `${formatCount(from)} to ${formatCount(to)}`;
}

/** Way is a button that puts right what cannot be filled. */
export interface Way {
  id: string;
  label: string;
  /** apply is the recipe with it put right. */
  apply: (recipe: Recipe) => Recipe;
}

const INSTEAD: Readonly<Record<string, string>> = {
  fixed: "Use one fixed value",
  null: "Leave it NULL",
  default: "Use its default",
};

/** waysOn are the ways past a problem of a column, or of a table's count where column is empty. */
export function waysOn(problem: TestDataProblem, table: string, column: string): Way[] {
  const most = Number(problem.mostRows);
  return [
    ...problem.generators.flatMap((id): Way[] =>
      column !== "" && INSTEAD[id] !== undefined
        ? [
            {
              id,
              label: INSTEAD[id],
              apply: (recipe) => withColumn(recipe, table, column, { generator: { id } }),
            },
          ]
        : [],
    ),
    ...(most > 0
      ? [
          {
            id: "rows",
            label: `Fill ${formatCount(most)} ${most === 1 ? "row" : "rows"}`,
            apply: (recipe: Recipe) =>
              withTable(recipe, table, { rows: most, perParent: undefined }),
          },
        ]
      : []),
    ...(problem.addTable !== ""
      ? [
          {
            id: "table",
            label: `Add ${problem.addTable}`,
            apply: (recipe: Recipe) => withChecked(recipe, [problem.addTable], true),
          },
        ]
      : []),
  ];
}
