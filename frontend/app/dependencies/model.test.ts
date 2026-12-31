import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  BlockingViewSchema,
  type ChangeDependents,
  ChangeDependentsSchema,
  type Dependency,
  DependencyDirection,
  DependencyEffect,
  DependencyEvidence,
  DependencyKind,
  DependencyLevelSchema,
  DependencyObjectSchema,
  DependencySchema,
} from "~/gen/dbselect/v1/dependency_pb";
import {
  brokenBy,
  brokenRest,
  changeHead,
  columnsOf,
  countedKinds,
  groupsOf,
  isAbove,
  isLoud,
  marker,
  opensLevel,
  refusal,
  stoppedBy,
  touchedCount,
  touchedName,
  touches,
  viewsInTheWay,
  viewsKey,
  written,
} from "./model";

const { USED_BY, USES } = DependencyDirection;
const { STOPS, GOES, BREAKS, UNKNOWN, UNSPECIFIED } = DependencyEffect;
const { RECORDED, NAMED } = DependencyEvidence;

function dependent(
  object: { kind: DependencyKind; name: string; table?: string; id?: string; type?: string },
  effect = STOPS,
  evidence = RECORDED,
): Dependency {
  return create(DependencySchema, {
    object: create(DependencyObjectSchema, { schema: "public", ...object }),
    effect,
    evidence,
  });
}

function changed(
  change: {
    object?: { kind: DependencyKind; name: string };
    column?: string;
    dataType?: string;
    views?: { schema: string; name: string }[];
  },
  ...dependencies: Dependency[]
): ChangeDependents {
  const { object, views = [], ...rest } = change;
  return create(ChangeDependentsSchema, {
    ...rest,
    object: create(DependencyObjectSchema, {
      kind: DependencyKind.TABLE,
      schema: "public",
      name: "orders",
      ...object,
    }),
    views: views.map((v) => create(BlockingViewSchema, v)),
    level: create(DependencyLevelSchema, { dependencies }),
  });
}

const touch = (change: ChangeDependents, key = "k") => ({ key, change });
const view = (name: string, effect = STOPS) =>
  dependent({ kind: DependencyKind.VIEW, name }, effect);
const routine = (name: string, effect = BREAKS, evidence = NAMED) =>
  dependent({ kind: DependencyKind.FUNCTION, name }, effect, evidence);
const onOrders = (kind: DependencyKind, name: string) =>
  dependent({ kind, name, table: "orders" }, GOES);

describe("groupsOf", () => {
  it("files dependents by what becomes of them, the gravest first, and leaves out what still works", () => {
    const groups = groupsOf(
      changed(
        { column: "total" },
        view("v_unknown", UNKNOWN),
        routine("report_totals"),
        view("v_stops"),
        view("v_fine", UNSPECIFIED),
        view("v_goes", GOES),
      ),
    );
    expect(groups.map((g) => [g.title, g.count, g.danger])).toEqual([
      ["Stops it", 1, true],
      ["Goes with it", 1, false],
      ["Left broken", 1, true],
      ["To check", 1, false],
    ]);
    expect(groups[0]?.sentence).toBe("The database refuses the drop while these exist.");
  });

  it("says a type change's words", () => {
    const [stops] = groupsOf(changed({ column: "total", dataType: "bigint" }, view("v")));
    expect(stops?.sentence).toBe("The database refuses the change while these exist.");
  });

  it("puts a dropped table's own parts aside, and never another table's", () => {
    const theirs = dependent(
      { kind: DependencyKind.TRIGGER, name: "audit", table: "invoices" },
      GOES,
    );
    const [goes] = groupsOf(
      changed(
        {},
        onOrders(DependencyKind.KEY, "orders_pkey"),
        onOrders(DependencyKind.INDEX, "orders_day"),
        theirs,
      ),
    );
    expect(goes?.count).toBe(3);
    expect(goes?.own.map((d) => d.object?.name)).toEqual(["orders_pkey", "orders_day"]);
    expect(goes?.items).toEqual([theirs]);
  });
});

describe("counts", () => {
  it("counts a dependent of two changes once, and none that a change leaves working", () => {
    const all = [
      touch(changed({ column: "a" }, view("both"), view("fine", UNSPECIFIED))),
      touch(changed({ column: "b" }, view("both"), view("maybe", UNKNOWN))),
    ];
    expect(touchedCount(all)).toBe(2);
    expect(stoppedBy(all)).toHaveLength(1);
    expect(brokenBy(all)).toHaveLength(0);
  });

  it("counts a dropped column's index, and not a dropped table's own key", () => {
    const index = onOrders(DependencyKind.INDEX, "orders_day");
    expect(touchedCount([touch(changed({}, index, view("both")))])).toBe(1);
    expect(touchedCount([touch(changed({ column: "day" }, index))])).toBe(1);
  });

  it("is loud only for what stops a change or is left broken", () => {
    expect(isLoud([touch(changed({}, view("v", GOES), view("w", UNKNOWN)))])).toBe(false);
    expect(isLoud([touch(changed({}, view("v", GOES), routine("f")))])).toBe(true);
    expect(isLoud([touch(changed({}, view("v")))])).toBe(true);
  });

  it("counts kinds in words, and an unknown kind in the database's own", () => {
    expect(
      countedKinds([
        { ...onOrders(DependencyKind.INDEX, "a").object! },
        { ...onOrders(DependencyKind.INDEX, "b").object! },
        dependent({ kind: DependencyKind.OTHER, type: "policy", name: "p" }).object!,
        dependent({ kind: DependencyKind.OTHER, type: "policy", name: "q" }).object!,
        dependent({ kind: DependencyKind.CHECK, name: "c" }).object!,
      ]),
    ).toEqual(["2 indexes", "2 policies", "1 check"]);
  });
});

describe("words", () => {
  it("says why a drop will be refused", () => {
    const key = (name: string) =>
      dependent({ kind: DependencyKind.FOREIGN_KEY, name, table: "invoices" });
    expect(refusal("orders", [key("a"), key("b")])).toBe(
      "The database will refuse this drop while 2 foreign keys reference orders.",
    );
    expect(refusal("orders", [key("a"), view("v")])).toBe(
      "The database will refuse this drop while 1 foreign key references orders and 1 view uses it.",
    );
    expect(refusal("orders", [view("v"), view("w"), routine("f", STOPS)])).toBe(
      "The database will refuse this drop while 2 views and 1 function use orders.",
    );
  });

  it("says what is left broken, and how that is known", () => {
    expect(brokenRest([routine("a"), routine("b")])).toBe(
      "stay, and fail the next time they run. Both were found by reading their source, which can be wrong.",
    );
    expect(brokenRest([routine("a")])).toBe(
      "stays, and fails the next time it runs. It was found by reading its source, which can be wrong.",
    );
    expect(brokenRest([view("v", BREAKS), view("w", BREAKS)])).toBe(
      "stay, and fail the next time they are used.",
    );
    expect(brokenRest([view("v", BREAKS), routine("a"), routine("b", BREAKS, RECORDED)])).toBe(
      "stay, and fail the next time they are used. 1 of them was found by reading its source, which can be wrong.",
    );
  });

  it("heads each change as a statement", () => {
    const of = (kind: DependencyKind, name: string) => ({ object: { kind, name } });
    const heads: [ChangeDependents, string][] = [
      [changed({ column: "total" }), "DROP COLUMN total"],
      [changed({ column: "total", dataType: "bigint" }), "ALTER COLUMN total TYPE bigint"],
      [changed(of(DependencyKind.KEY, "orders_pkey")), "DROP CONSTRAINT orders_pkey"],
      [changed(of(DependencyKind.INDEX, "orders_day")), "DROP INDEX orders_day"],
      [changed(of(DependencyKind.VIEW, "totals")), "DROP VIEW totals"],
      [changed({}), "DROP TABLE orders"],
    ];
    for (const [change, head] of heads) {
      expect(changeHead(change)).toBe(head);
    }
    expect(touchedName(changed({ column: "total" }))).toBe("orders.total");
  });
});

describe("the list", () => {
  const orders = dependent({ kind: DependencyKind.TABLE, name: "orders" }).object!;
  const totals = view("totals").object!;

  it("stops at what is already on the path, and tells overloads apart", () => {
    expect(isAbove([orders, totals], view("totals").object!)).toBe(true);
    expect(isAbove([orders], totals)).toBe(false);
    const one = dependent({ kind: DependencyKind.FUNCTION, name: "f", id: "f(integer)" }).object!;
    const two = dependent({ kind: DependencyKind.FUNCTION, name: "f", id: "f(text)" }).object!;
    expect(isAbove([one], two)).toBe(false);
  });

  it("opens a trigger only among what is used", () => {
    const trigger = onOrders(DependencyKind.TRIGGER, "audit").object!;
    expect(opensLevel(trigger, USED_BY)).toBe(false);
    expect(opensLevel(trigger, USES)).toBe(true);
    expect(opensLevel(totals, USED_BY)).toBe(true);
    expect(opensLevel(onOrders(DependencyKind.INDEX, "i").object!, USES)).toBe(false);
  });

  it("names what is on another table with that table", () => {
    const key = dependent({ kind: DependencyKind.FOREIGN_KEY, name: "fk", table: "invoices" });
    expect(written(key.object!, orders)).toEqual({ name: "fk", on: "public.invoices" });
    const index = onOrders(DependencyKind.INDEX, "orders_day");
    expect(written(index.object!, orders)).toEqual({ name: "orders_day", on: "" });
    const computed = onOrders(DependencyKind.GENERATED_COLUMN, "gross");
    expect(written(computed.object!, orders)).toEqual({ name: "public.orders.gross", on: "" });
  });

  it("says the columns used once", () => {
    const uses = (...columns: string[]) => ({ columns });
    expect(columnsOf(uses("id"), USES, "")).toEqual({ after: ".id", uses: "" });
    expect(columnsOf(uses("id", "day"), USES, "")).toEqual({ after: " (id, day)", uses: "" });
    expect(columnsOf(uses("id", "day"), USED_BY, "")).toEqual({ after: "", uses: "uses id, day" });
    expect(columnsOf(uses("id"), USED_BY, "id")).toEqual({ after: "", uses: "" });
    expect(columnsOf(uses("a", "b", "c", "d", "e", "f"), USED_BY, "").uses).toBe(
      "uses a, b, c, d, and 2 more",
    );
  });

  it("marks a name as a whole word, whatever its case", () => {
    const found = (names: string[], text: string) =>
      [...text.matchAll(marker(names)!)].map((m) => m[0]);
    expect(found(["orders"], 'FROM Orders o JOIN orders_old JOIN "orders"')).toEqual([
      "Orders",
      "orders",
    ]);
    expect(found(["a.b"], "a.b axb")).toEqual(["a.b"]);
    expect(marker(["", ""])).toBeUndefined();
  });
});

describe("touches", () => {
  const alter = (change: NonNullable<Parameters<typeof touches>[0]["change"]>) => ({ change });

  it("asks only about a drop or another type", () => {
    const table = (part: object) =>
      alter({
        case: "alterTable",
        value: { name: "orders", changes: [{ change: part as never }] },
      });
    expect(touches(alter({ case: "dropTable", value: "orders" }))).toBe(true);
    expect(touches(table({ case: "dropColumn", value: "total" }))).toBe(true);
    expect(touches(table({ case: "alterColumn", value: { name: "a", dataType: "text" } }))).toBe(
      true,
    );
    expect(touches(table({ case: "alterColumn", value: { name: "a", nullable: true } }))).toBe(
      false,
    );
    expect(touches(table({ case: "setComment", value: "x" }))).toBe(false);
    expect(touches(alter({ case: "dropSequence", value: "s" }))).toBe(false);
  });
});

describe("the views in the way", () => {
  const blocking = (name: string) => ({ schema: "public", name });

  it("is each view once over every type change, and a consent is for these alone", () => {
    const one = touch(changed({ dataType: "text", views: [blocking("a"), blocking("b")] }));
    const two = touch(changed({ dataType: "text", views: [blocking("b"), blocking("c")] }));
    expect(viewsInTheWay([one, two]).map((v) => v.name)).toEqual(["a", "b", "c"]);
    expect(viewsKey(viewsInTheWay([one, two]))).toBe(viewsKey(viewsInTheWay([two, one])));
    expect(viewsKey(viewsInTheWay([one]))).not.toBe(viewsKey(viewsInTheWay([one, two])));
  });
});
