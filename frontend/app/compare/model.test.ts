import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import type { TableChangeSchema } from "~/gen/dbselect/v1/table_change_pb";
import {
  DifferenceAction,
  SchemaDifferenceSchema,
  SchemaObjectKind,
  type SchemaDifference,
} from "~/gen/dbselect/v1/schema_compare_pb";
import {
  all,
  byHand,
  changesOf,
  changesRoutine,
  chosen,
  described,
  droppedTables,
  grouped,
  inline,
  isChecked,
  makesRoutine,
  matching,
  partOf,
  remakes,
  replacesKey,
  setAll,
  ticked,
} from "./model";

const TABLE = SchemaObjectKind.TABLE;
const alter = { change: { case: "alterTable", value: { name: "users" } } } as const;

function difference(init: MessageInitShape<typeof SchemaDifferenceSchema>): SchemaDifference {
  return create(SchemaDifferenceSchema, init);
}

// What a compare of two small schemas answers, in the order it is applied.
const differences = [
  difference({
    id: "table:users/index:users_name_idx",
    objectKind: TABLE,
    object: "users",
    part: "index users_name_idx",
    action: DifferenceAction.DROP,
    change: alter,
    destructive: true,
  }),
  difference({
    id: "view:active_users/query",
    objectKind: SchemaObjectKind.VIEW,
    object: "active_users",
    part: "query",
    action: DifferenceAction.CHANGE,
    sourceText: "SELECT id, email\nFROM users\nWHERE active",
    targetText: "SELECT id FROM users",
    change: { change: { case: "createView", value: { name: "active_users" } } },
  }),
  difference({
    id: "sequence:order_numbers",
    objectKind: SchemaObjectKind.SEQUENCE,
    object: "order_numbers",
    action: DifferenceAction.ADD,
    change: { change: { case: "createSequence", value: { name: "order_numbers" } } },
  }),
  difference({
    id: "table:invoices",
    objectKind: TABLE,
    object: "invoices",
    action: DifferenceAction.ADD,
    change: { change: { case: "createTable", value: { name: "invoices" } } },
  }),
  difference({
    id: "table:old_audit",
    objectKind: TABLE,
    object: "old_audit",
    action: DifferenceAction.DROP,
    change: { change: { case: "dropTable", value: "old_audit" } },
    destructive: true,
  }),
  difference({
    id: "table:users/column:last_seen",
    objectKind: TABLE,
    object: "users",
    part: "column last_seen",
    action: DifferenceAction.ADD,
    sourceText: "timestamptz",
    change: alter,
  }),
  difference({
    id: "table:users/column:id",
    objectKind: TABLE,
    object: "users",
    part: "column id",
    action: DifferenceAction.CHANGE,
    sourceText: "bigint GENERATED ALWAYS AS IDENTITY",
    targetText: "integer",
    reason: "an identity column's change is made by hand",
  }),
];
const ids = (list: readonly SchemaDifference[]) => list.map((d) => d.id);

describe("a function", () => {
  const twice = (init: MessageInitShape<typeof SchemaDifferenceSchema>) =>
    difference({
      objectKind: SchemaObjectKind.FUNCTION,
      object: "twice(integer)",
      ...init,
    });
  const changed = twice({
    id: "routine:twice(integer)",
    action: DifferenceAction.CHANGE,
    change: { change: { case: "replaceRoutine", value: { id: "twice(integer)", remake: true } } },
  });
  const made = twice({
    id: "routine:twice(text)",
    object: "twice(text)",
    action: DifferenceAction.ADD,
    change: { change: { case: "createRoutine", value: { id: "twice(text)" } } },
  });

  it("is named by its arguments, each overload a group of its own after the sequences", () => {
    expect(
      grouped([made, changed, ...differences])
        .slice(-2)
        .map((g) => g.object),
    ).toEqual(["twice(integer)", "twice(text)"]);
    expect(described(changed)).toBe("function twice(integer)");
    expect(matching([changed, ...differences], "function twice")).toEqual([changed]);
  });

  it("is known by what its change does", () => {
    expect([changed, made].map(remakes)).toEqual([true, false]);
    expect([changed, made].map(changesRoutine)).toEqual([true, false]);
    expect([changed, made].map(makesRoutine)).toEqual([false, true]);
  });
});

describe("replacesKey", () => {
  it("is a key or an index that changes, not one that is only dropped or new", () => {
    const altering = (
      ...changes: NonNullable<MessageInitShape<typeof TableChangeSchema>["change"]>[]
    ) =>
      difference({
        change: {
          change: {
            case: "alterTable",
            value: { name: "pets", changes: changes.map((change) => ({ change })) },
          },
        },
      });
    const dropKey = { case: "dropConstraint", value: { name: "k" } } as const;
    const addKey = { case: "addConstraint", value: { name: "k" } } as const;
    const dropIndex = { case: "dropIndex", value: "i" } as const;
    const addIndex = { case: "addIndex", value: { name: "i" } } as const;
    expect(replacesKey(altering(dropKey, addKey))).toBe(true);
    expect(replacesKey(altering(dropIndex, addIndex))).toBe(true);
    expect(replacesKey(altering(dropKey))).toBe(false);
    expect(replacesKey(altering(addIndex))).toBe(false);
  });
});

describe("grouped", () => {
  it("files the differences under their objects, tables first and by name, each object's in the order applied", () => {
    expect(
      grouped(differences).map((g) => [g.object, g.own?.id ?? null, ...g.parts.map((d) => d.id)]),
    ).toEqual([
      ["invoices", "table:invoices"],
      ["old_audit", "table:old_audit"],
      [
        "users",
        null,
        "table:users/index:users_name_idx",
        "table:users/column:last_seen",
        "table:users/column:id",
      ],
      ["active_users", null, "view:active_users/query"],
      ["order_numbers", "sequence:order_numbers"],
    ]);
    expect(grouped(differences).map((g) => all(g).length)).toEqual([1, 1, 3, 1, 1]);
  });
});

describe("the boxes", () => {
  it("start ticked but for what is destructive and what is made by hand", () => {
    expect(ids(chosen(differences, {}))).toEqual([
      "view:active_users/query",
      "sequence:order_numbers",
      "table:invoices",
      "table:users/column:last_seen",
    ]);
  });

  it("keep what the customer turned, in the response's order, and never tick what cannot be applied", () => {
    const overrides = {
      "table:old_audit": true,
      "table:invoices": false,
      "table:users/column:id": true,
    };
    const picked = chosen(differences, overrides);
    expect(ids(picked)).toEqual([
      "view:active_users/query",
      "sequence:order_numbers",
      "table:old_audit",
      "table:users/column:last_seen",
    ]);
    expect(changesOf(picked).map((c) => c.change.case)).toEqual([
      "createView",
      "createSequence",
      "dropTable",
      "alterTable",
    ]);
    expect(droppedTables(picked)).toEqual(["old_audit"]);
    expect(isChecked(differences[6]!, overrides)).toBe(false);
  });

  it("say of several whether all, some, or none are ticked, or that none can be", () => {
    const users = all(grouped(differences)[2]!);
    const tests: Record<string, { overrides: Record<string, boolean>; want: string }> = {
      "as they start": { overrides: {}, want: "some" },
      "the drop ticked too": {
        overrides: { "table:users/index:users_name_idx": true },
        want: "all",
      },
      "the column unticked": { overrides: { "table:users/column:last_seen": false }, want: "none" },
    };
    for (const [name, tt] of Object.entries(tests)) {
      expect(ticked(users, tt.overrides), name).toBe(tt.want);
    }
    expect(ticked([differences[6]!], {})).toBe("off");
  });

  it("are turned together: on leaves the drops alone unless they are asked for, off takes every one", () => {
    const off = setAll(differences, {}, false);
    expect(chosen(differences, off)).toEqual([]);
    expect(ids(chosen(differences, setAll(differences, off, true, true)))).toEqual(
      ids(chosen(differences, {})),
    );
    expect(chosen(differences, setAll(differences, off, true)).length).toBe(6);
    // A drop the customer ticked stays ticked when the rest are.
    const one = { ...off, "table:old_audit": true };
    expect(ids(chosen(differences, setAll(differences, one, true, true)))).toContain(
      "table:old_audit",
    );
  });
});

describe("partOf", () => {
  it("reads what a part is and its name", () => {
    const tests: Record<string, { kind: string; name: string }> = {
      "column email": { kind: "column", name: "email" },
      "index users_name_idx": { kind: "index", name: "users_name_idx" },
      "foreign key orders_customer_fkey": { kind: "foreign key", name: "orders_customer_fkey" },
      "primary key": { kind: "primary key", name: "" },
      "comment on column email": { kind: "comment on column", name: "email" },
      "exclusion constraint no_overlap": { kind: "exclusion constraint", name: "no_overlap" },
      comment: { kind: "comment", name: "" },
      "check price positive": { kind: "check", name: "price positive" },
      query: { kind: "query", name: "" },
      "": { kind: "", name: "" },
    };
    for (const [part, want] of Object.entries(tests)) {
      expect(partOf(part), part).toEqual(want);
    }
  });
});

describe("matching", () => {
  it("finds a filter's every word in an object, a part, a side's text, or what is done", () => {
    const tests: Record<string, string[]> = {
      "": ids(differences),
      users: [
        "table:users/index:users_name_idx",
        "view:active_users/query",
        "table:users/column:last_seen",
        "table:users/column:id",
      ],
      "users column": ["table:users/column:last_seen", "table:users/column:id"],
      TIMESTAMPTZ: ["table:users/column:last_seen"],
      "drop table": ["table:users/index:users_name_idx", "table:old_audit"],
      sequence: ["sequence:order_numbers"],
      nothing: [],
    };
    for (const [needle, want] of Object.entries(tests)) {
      expect(ids(matching(differences, needle)), needle).toEqual(want);
    }
  });
});

describe("a difference's words", () => {
  it("name it, and keep a long text off its row", () => {
    expect(differences.map(described)).toEqual([
      "index users_name_idx of table users",
      "query of view active_users",
      "sequence order_numbers",
      "table invoices",
      "table old_audit",
      "column last_seen of table users",
      "column id of table users",
    ]);
    expect(differences.map(inline)).toEqual([true, false, true, true, true, true, true]);
    expect(byHand(differences)).toBe(1);
  });
});
