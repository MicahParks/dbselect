import { create } from "@bufbuild/protobuf";
import {
  CompletionContext,
  type CompletionResult,
  type CompletionSource,
} from "@codemirror/autocomplete";
import { PostgreSQL, sql } from "@codemirror/lang-sql";
import { ensureSyntaxTree } from "@codemirror/language";
import { EditorState } from "@codemirror/state";
import { describe, expect, it } from "vitest";

import { SchemaSchema } from "~/gen/dbselect/v1/catalog_pb";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { completionSchema, otherSchemas } from "./completion";

describe("completionSchema", () => {
  const schemas = [
    create(SchemaSchema, {
      name: "public",
      relations: [{ name: "users", columns: ["id", "email"] }],
    }),
    create(SchemaSchema, { name: "shop", relations: [{ name: "orders", columns: ["id"] }] }),
  ];

  it("nests columns under relations under schemas, and offers the default schema's relations unqualified", () => {
    expect(completionSchema(schemas, "shop")).toEqual({
      public: { users: ["id", "email"] },
      shop: { orders: ["id"] },
      orders: ["id"],
    });
  });

  it("offers nothing unqualified when the connection has no default schema", () => {
    expect(completionSchema(schemas, "")).toEqual({
      public: { users: ["id", "email"] },
      shop: { orders: ["id"] },
    });
  });

  it("offers every relation alone where the schemas are only filed, as Firebird's", () => {
    expect(completionSchema(schemas, "public", true)).toEqual({
      users: ["id", "email"],
      orders: ["id"],
    });
  });

  it("is empty before the catalog loads", () => {
    expect(completionSchema(undefined, "public")).toEqual({});
  });
});

describe("otherSchemas", () => {
  const schemas = [
    create(SchemaSchema, {
      name: "public",
      relations: [{ name: "users", columns: ["id", "email"] }],
    }),
    create(SchemaSchema, {
      name: "shop",
      relations: [
        { name: "orders", columns: ["id", "total"] },
        { name: "Order Lines", columns: ["sku"] },
      ],
    }),
    create(SchemaSchema, { name: "archive", relations: [{ name: "orders", columns: ["id"] }] }),
  ];

  /** complete asks every source of the SQL editor's at the | in text, or at its end. */
  function complete(text: string, explicit = false, engine = Engine.POSTGRESQL) {
    const at = text.includes("|") ? text.indexOf("|") : text.length;
    const others = otherSchemas(schemas, "public", engine);
    const opened = EditorState.create({
      doc: text.replace("|", ""),
      extensions: [
        sql({ dialect: PostgreSQL, schema: completionSchema(schemas, "public") }),
        others ? PostgreSQL.language.data.of({ autocomplete: others }) : [],
      ],
    });
    // A new state parses for 20 ms at most, which a busy machine can use up before the tree is whole.
    ensureSyntaxTree(opened, opened.doc.length, Infinity);
    const { state } = opened.update({});
    const context = new CompletionContext(state, at, explicit);
    const results = state
      .languageDataAt<CompletionSource>("autocomplete", at)
      .map((source) => source(context) as CompletionResult | null);
    return {
      others: others?.(context) as CompletionResult | null | undefined,
      labels: results.flatMap((result) => result?.options.map((o) => o.label) ?? []),
    };
  }

  it("offers a name typed alone every other schema's relations, each with its schema", () => {
    const { others } = complete("SELECT * FROM ord");
    expect(others?.from).toBe("SELECT * FROM ".length);
    expect(others?.options.map((o) => [o.label, o.detail, o.apply])).toEqual([
      ["orders", "shop", '"shop"."orders"'],
      ["Order Lines", "shop", '"shop"."Order Lines"'],
      ["orders", "archive", '"archive"."orders"'],
    ]);
  });

  it("ranks them under the default schema's relations and the keywords", () => {
    const { others, labels } = complete("SELECT * FROM u");
    expect(labels).toContain("users");
    expect(others?.options.every((o) => (o.boost ?? 0) < -1)).toBe(true);
  });

  it("quotes as the engine does", () => {
    const applied = (engine: Engine) =>
      complete("SELECT * FROM ord", false, engine).others?.options[0]?.apply;
    expect(applied(Engine.MYSQL)).toBe("`shop`.`orders`");
    expect(applied(Engine.SQLSERVER)).toBe("[shop].[orders]");
  });

  it("leaves a name after a dot to its schema's own list", () => {
    expect(complete("SELECT * FROM shop.").others).toBeNull();
    expect(complete("SELECT * FROM shop.ord").others).toBeNull();
    expect(complete("SELECT * FROM shop.").labels).toEqual(["orders", "Order Lines"]);
  });

  it("lists at an empty spot only when asked, and never in text", () => {
    expect(complete("SELECT * FROM ").others).toBeNull();
    expect(complete("SELECT * FROM ", true).others?.options).toHaveLength(3);
    expect(complete("SELECT 'ord", true).others).toBeNull();
    expect(complete("SELECT 1 -- ord", true).others).toBeNull();
  });

  it("matches a name typed in quotes, and replaces the quotes", () => {
    const { others } = complete('SELECT * FROM "Ord|"');
    expect(others?.from).toBe("SELECT * FROM ".length);
    expect(others?.to).toBe('SELECT * FROM "Ord"'.length);
    expect(others?.options.map((o) => [o.label, o.apply])).toContainEqual([
      '"Order Lines"',
      '"shop"."Order Lines"',
    ]);
  });

  it("keeps the columns after an alias of a relation it inserted", () => {
    expect(complete('SELECT o.| FROM "shop"."orders" o').labels).toEqual(["id", "total"]);
    expect(complete('SELECT l.| FROM "shop"."Order Lines" AS l').labels).toEqual(["sku"]);
  });

  it("is nothing where the schemas are only filed, or none is another's", () => {
    expect(otherSchemas(schemas, "public", Engine.FIREBIRD)).toBeUndefined();
    expect(otherSchemas(schemas.slice(0, 1), "public", Engine.POSTGRESQL)).toBeUndefined();
    expect(otherSchemas(undefined, "public", Engine.POSTGRESQL)).toBeUndefined();
  });
});
