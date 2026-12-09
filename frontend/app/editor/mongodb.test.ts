import { create } from "@bufbuild/protobuf";
import { CompletionContext } from "@codemirror/autocomplete";
import { EditorState } from "@codemirror/state";
import { describe, expect, it } from "vitest";

import { RelationKind, SchemaSchema } from "~/gen/dbselect/v1/catalog_pb";
import { mongoCompletion } from "./mongodb";

const catalog = {
  defaultSchema: "shop",
  schemas: [
    create(SchemaSchema, {
      name: "shop",
      relations: [
        { name: "orders", columns: ["_id", "status", "total"] },
        { name: "order lines", columns: ["sku"] },
        { name: "open_orders", kind: RelationKind.VIEW },
      ],
    }),
    create(SchemaSchema, { name: "audit", relations: [{ name: "events", columns: ["at"] }] }),
  ],
};

function labels(text: string, explicit = false): string[] {
  const state = EditorState.create({ doc: text });
  const result = mongoCompletion(catalog)(new CompletionContext(state, text.length, explicit));
  return result?.options.map((o) => o.label) ?? [];
}

describe("mongoCompletion", () => {
  it("offers the default database's collections and db's methods after db.", () => {
    const got = labels("db.");
    expect(got).toEqual(
      expect.arrayContaining([
        "orders",
        "order lines",
        "open_orders",
        "getCollection",
        "runCommand",
      ]),
    );
    expect(got).not.toContain("events");
  });

  it("offers another database's collections after getSiblingDB", () => {
    expect(labels('db.getSiblingDB("audit").')).toContain("events");
  });

  it("offers a collection's methods, and a cursor's after find", () => {
    expect(labels("db.orders.")).toEqual(
      expect.arrayContaining(["find", "aggregate", "updateOne"]),
    );
    expect(labels('db.getCollection("order lines").fi')).toContain("find");
    expect(labels("db.orders.find({}).")).toEqual(
      expect.arrayContaining(["sort", "limit", "explain"]),
    );
  });

  it("offers the collection's fields and the operators at a key", () => {
    const got = labels("db.orders.find({st");
    expect(got).toEqual(expect.arrayContaining(["status", "total", "$gt"]));
    expect(labels("db.orders.find({status: {$")).toEqual(expect.arrayContaining(["$in", "$regex"]));
  });

  it("offers a statement's words at its start, and nothing unasked in white space", () => {
    expect(labels("", true)).toEqual(expect.arrayContaining(["db", "use", "startTransaction()"]));
    expect(labels("db.orders.find({}) ")).toEqual([]);
  });
});
