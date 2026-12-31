import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  TestDataGeneratorInfoSchema,
  TestDataKind,
  TestDataPlanSchema,
  TestDataRecipeSchema,
  TestDataTableSchema,
} from "~/gen/dbselect/v1/test_data_pb";
import {
  blocked,
  blockedWhy,
  changedSince,
  choicesOf,
  choicesText,
  fitted,
  guessed,
  isChecked,
  newSeed,
  offered,
  readRecipe,
  roughly,
  samplesOf,
  sent,
  shownOf,
  totalOf,
  waysOn,
  withChecked,
  withColumn,
  withRows,
  withTable,
  yours,
  type Recipe,
} from "./model";

const table = (init: MessageInitShape<typeof TestDataTableSchema>) =>
  create(TestDataTableSchema, init);

const customers = table({
  name: "customers",
  filled: true,
  rows: 100n,
  heldRows: 3n,
  triggers: ["audit"],
  columns: [
    { name: "id", type: "integer", kind: TestDataKind.NUMBER, databaseFills: "identity" },
    { name: "email", type: "text", kind: TestDataKind.TEXT, guess: { id: "email" } },
  ],
  sampleRows: [
    { cells: [{ isNull: true }, { text: "a@example.com" }] },
    { cells: [{ isNull: true }, { text: "b@example.com" }] },
  ],
});
const orders = table({
  name: "orders",
  filled: true,
  rows: 300n,
  parents: [{ foreignKey: "orders_customer_fk", columns: ["customer_id"], table: "customers" }],
  columns: [
    { name: "customer_id", type: "integer", kind: TestDataKind.NUMBER, references: "customers" },
    { name: "shape", type: "geometry", kind: TestDataKind.OWN, problem: { message: "No." } },
  ],
});
const logs = table({ name: "logs", refusal: "logs is a MyISAM table." });

const empty: Recipe = { seed: "k3f9m2", today: "2026-12-31", tables: {} };
const both = withChecked(empty, ["customers", "orders"], true);

describe("a recipe", () => {
  it("is kept as text and read back, and a text that is none is not read", () => {
    const recipe = withColumn(both, "customers", "email", { nullPercent: 5 });
    expect(readRecipe(JSON.stringify(recipe))).toEqual(recipe);
    for (const text of [undefined, "", "null", "{", '{"seed":"a"}', '{"seed":1,"tables":{}}']) {
      expect(readRecipe(text)).toBeUndefined();
    }
  });

  it("leaves a table out without losing what was chosen for it", () => {
    const chosen = withTable(both, "orders", { rows: 5000 });
    const out = withChecked(chosen, ["orders"], false);
    expect(isChecked(out, "orders")).toBe(false);
    expect(withChecked(out, ["orders"], true).tables.orders?.rows).toBe(5000);
  });

  it("sets every checked table's rows but those a parent counts", () => {
    const perParent = { foreignKey: "orders_customer_fk", from: 1, to: 3 };
    const recipe = withRows(
      withChecked(withTable(both, "orders", { perParent }), ["logs"], false),
      1000,
    );
    expect(recipe.tables.customers?.rows).toBe(1000);
    expect(recipe.tables.orders).toMatchObject({ rows: 100, perParent });
  });

  it("goes back to a column's guess once nothing is chosen for it", () => {
    const one = withColumn(both, "customers", "email", { generator: { id: "word" } });
    expect(yours(one)).toBe(1);
    expect(yours(withColumn(one, "customers", "email", {}))).toBe(0);
    expect(guessed(one)).toEqual({ ...both, tables: guessed(both).tables });
  });

  it("is sent with a count of its rows or its parent's, and a column's choices alone", () => {
    const perParent = { foreignKey: "orders_customer_fk", from: 0, to: 10 };
    const message = create(
      TestDataRecipeSchema,
      sent(
        withColumn(withTable(both, "orders", { perParent }), "customers", "email", {
          generator: { id: "fixed", value: "x" },
        }),
      ),
    );
    expect(message.tables[0]).toMatchObject({
      table: "customers",
      count: { case: "rows", value: 100n },
      columns: [{ column: "email", generator: { id: "fixed", value: "x" } }],
    });
    // A percent that was not chosen is not sent as 0, which would be a choice.
    expect(Object.hasOwn(message.tables[0]!.columns[0]!, "nullPercent")).toBe(false);
    expect(message.tables[1]?.count).toMatchObject({ case: "perParent", value: perParent });
  });

  it("drops what a changed schema no longer has, and leaves out what cannot be filled", () => {
    let recipe = withChecked(both, ["logs", "gone"], true);
    recipe = withColumn(recipe, "customers", "email", { nullPercent: 1 });
    recipe = withColumn(recipe, "customers", "fax", { nullPercent: 1 });
    recipe = withTable(recipe, "orders", { perParent: { foreignKey: "old_fk", from: 0, to: 1 } });
    const now = fitted(recipe, [customers, orders, logs]);
    expect(Object.keys(now.tables)).toEqual(["customers", "orders", "logs"]);
    expect(Object.keys(now.tables.customers?.columns ?? {})).toEqual(["email"]);
    expect(now.tables.orders?.perParent).toBeUndefined();
    expect(isChecked(now, "logs")).toBe(false);
  });

  it("has a seed that differs each time", () => {
    expect(newSeed()).toMatch(/^[a-z2-9]{6}$/);
    expect(newSeed()).not.toBe(newSeed());
  });
});

describe("a plan", () => {
  const plan = create(TestDataPlanSchema, { tables: [customers, orders, logs] });

  it("adds up its filled tables", () => {
    expect(totalOf(plan)).toEqual({ tables: 2, rows: 400, triggers: 1, holding: 1 });
  });

  it("is blocked by a column, or by a table's count, of a table that is filled", () => {
    expect(blocked(plan)).toEqual([{ table: "orders", column: "shape" }]);
    expect(blockedWhy(blocked(plan))).toContain("1 column can't be filled.");
    const counted = table({ name: "t", filled: true, problem: { message: "Too many." } });
    expect(blockedWhy(blocked(create(TestDataPlanSchema, { tables: [counted] })))).toContain(
      "1 table can't be filled as planned.",
    );
    const out = table({ ...orders, filled: false });
    expect(blocked(create(TestDataPlanSchema, { tables: [out] }))).toEqual([]);
  });

  it("says how its tables changed, and nothing of tables it does not fill", () => {
    const grown = table({
      name: "customers",
      columns: [{ name: "id" }, { name: "phone" }, { name: "city" }],
    });
    expect(changedSince(plan.tables, [grown, orders, logs])).toEqual({ gone: 1, added: 2 });
    expect(changedSince(plan.tables, [customers, orders, logs, table({ name: "new" })])).toBe(
      undefined,
    );
  });

  it("samples a column by its place in the row", () => {
    expect(samplesOf(customers, customers.columns[1]!).map((c) => c.text)).toEqual([
      "a@example.com",
      "b@example.com",
    ]);
  });
});

describe("the filter", () => {
  const tables = [customers, orders, logs];
  const names = (needle: string, look = false, recipe = both) =>
    shownOf(tables, recipe, needle, look).map((s) => [
      s.table.name,
      s.found,
      s.columns.map((c) => c.name),
    ]);

  it("shows a table it names whole, and a table with a column it names by that column", () => {
    expect(names("CUSTOMER")).toEqual([
      ["customers", false, ["id", "email"]],
      ["orders", true, ["customer_id"]],
    ]);
    expect(names("nothing")).toEqual([]);
  });

  it("shows only what cannot be filled or was changed by hand", () => {
    expect(names("", true)).toEqual([["orders", false, ["shape"]]]);
    const mine = withColumn(both, "customers", "email", { nullPercent: 5 });
    expect(names("", true, mine)).toEqual([
      ["customers", false, ["email"]],
      ["orders", false, ["shape"]],
    ]);
  });
});

describe("a column's generators", () => {
  const info = (id: string, ...kinds: TestDataKind[]) =>
    create(TestDataGeneratorInfoSchema, { id, label: id, kinds });
  const all = [
    info("fixed", TestDataKind.TEXT, TestDataKind.NUMBER, TestDataKind.OWN),
    info("email", TestDataKind.TEXT),
    info("null", TestDataKind.TEXT, TestDataKind.NUMBER),
    info("default", TestDataKind.TEXT, TestDataKind.NUMBER),
    info("key", TestDataKind.TEXT, TestDataKind.NUMBER),
  ];
  const ids = (column: Parameters<typeof offered>[1]) => offered(all, column).map((g) => g.id);

  it("are those of its kind, the guess first, and NULL, a default, and a key only where it has them", () => {
    expect(ids(customers.columns[1]!)).toEqual(["email", "fixed"]);
    expect(ids(orders.columns[0]!)).toEqual(["fixed", "key"]);
    const loose = table({
      columns: [{ kind: TestDataKind.TEXT, nullable: true, hasDefault: true }],
    });
    expect(ids(loose.columns[0]!)).toEqual(["fixed", "email", "null", "default"]);
  });

  it("read a list of values with a weight after a comma", () => {
    const choices = [
      { value: "gold", weight: 5 },
      { value: "Paris, France", weight: 1 },
      { value: "silver", weight: 1 },
    ];
    expect(choicesOf("gold, 5\nParis, France\n\nsilver")).toEqual(choices);
    expect(choicesOf(choicesText(choices))).toEqual(choices);
  });
});

describe("a way on", () => {
  const problem = (init: object) =>
    table({ columns: [{ problem: { message: "No.", ...init } }] }).columns[0]!.problem!;

  it("uses another generator, fewer rows, or a parent too", () => {
    const [fixed] = waysOn(problem({ generators: ["fixed", "unknown"] }), "orders", "shape");
    expect(fixed?.label).toBe("Use one fixed value");
    expect(fixed?.apply(both).tables.orders?.columns).toEqual({
      shape: { generator: { id: "fixed" } },
    });

    const [rows] = waysOn(problem({ mostRows: 676n }), "orders", "code");
    expect(rows?.label).toBe("Fill 676 rows");
    const counted = withTable(both, "orders", {
      perParent: { foreignKey: "orders_customer_fk", from: 0, to: 10 },
    });
    expect(rows?.apply(counted).tables.orders).toMatchObject({ rows: 676, perParent: undefined });

    const [parent] = waysOn(problem({ addTable: "customers" }), "orders", "customer_id");
    expect(parent?.label).toBe("Add customers");
    expect(isChecked(parent!.apply(withChecked(both, ["customers"], false)), "customers")).toBe(
      true,
    );
  });
});

it("says a long count in words", () => {
  expect([999_999, 1_000_000, 4_120_000, 2e9].map(roughly)).toEqual([
    (999_999).toLocaleString(),
    "1 million",
    "4.1 million",
    "2 billion",
  ]);
});
