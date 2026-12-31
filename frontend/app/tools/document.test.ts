import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { RelationKind, SchemaSchema } from "~/gen/dbselect/v1/catalog_pb";
import { DiagramForeignKeySchema, DiagramTableSchema } from "~/gen/dbselect/v1/diagram_pb";
import { SchemaDocumentFormat } from "~/gen/dbselect/v1/schema_document_pb";
import { DRAW_ALL, layout, listed } from "~/diagram/layout";
import {
  documentFormats,
  documentName,
  holdsOf,
  partsOf,
  planOf,
  requestOf,
  waitsFor,
  type Options,
} from "./document";

const [html, markdown] = documentFormats;
const options: Options = {
  scope: "schema",
  schema: "shop",
  schemas: [],
  tables: [],
  format: html,
  path: "",
  chosen: "",
};

const catalog = [
  create(SchemaSchema, {
    name: "shop",
    relations: [
      { name: "orders", kind: RelationKind.TABLE },
      { name: "paid", kind: RelationKind.VIEW },
    ],
    sequences: [{ name: "numbers" }],
    enumTypes: [{ name: "state" }],
  }),
  create(SchemaSchema, { name: "empty" }),
];
const holds = holdsOf(partsOf(options), catalog);

function drawn(count: number) {
  const tables = Array.from({ length: count }, (_, i) =>
    create(DiagramTableSchema, { name: `t${i}`, columns: [{ name: "id", dataType: "int" }] }),
  );
  const keys = [
    create(DiagramForeignKeySchema, {
      name: "fk",
      table: "t1",
      columns: ["id"],
      referencedTable: "t0",
      referencedColumns: ["id"],
    }),
    create(DiagramForeignKeySchema, {
      name: "out",
      table: "t1",
      columns: ["id"],
      referencedSchema: "other",
      referencedTable: "far",
    }),
  ];
  return layout(listed(tables, keys), keys);
}

describe("a schema document", () => {
  it("names its file by its schema, or by the database for several, with no date", () => {
    const parts = (...schemas: string[]) => schemas.map((schema) => ({ schema, relations: [] }));
    expect(documentName("/home/me/notes.db", parts("main"), ".html")).toBe("main-schema.html");
    expect(documentName("/home/me/notes.db", parts("a", "b"), ".md")).toBe("notes-schema.md");
  });

  it("counts what it will hold: tables picked bring no sequence or type", () => {
    expect(holds).toEqual({ tables: 1, views: 1, sequences: 1, enumTypes: 1, large: false });
    expect(holdsOf([{ schema: "shop", relations: ["orders"] }], catalog)).toEqual({
      tables: 1,
      views: 0,
      sequences: 0,
      enumTypes: 0,
      large: false,
    });
  });

  it("waits for something to document, then for a file", () => {
    expect(waitsFor({ ...options, scope: "schemas" }, holds)).toBe("Pick the schemas to document.");
    expect(waitsFor({ ...options, scope: "tables" }, holds)).toBe("Pick the tables to document.");
    const none = holdsOf([{ schema: "empty", relations: [] }], catalog);
    expect(waitsFor({ ...options, schema: "empty" }, none)).toBe("empty has no table to document.");
    expect(waitsFor(options, holds)).toBe("Choose the file to write.");
    expect(waitsFor({ ...options, path: "/tmp/a.html" }, holds)).toBe("");
  });

  it("sends a diagram as places, and none past what one drawing holds", () => {
    const plan = planOf(drawn(2));
    expect(plan?.boxes?.map((b) => [b.schema, b.table])).toEqual([
      ["", "t0"],
      ["", "t1"],
      ["other", "far"],
    ]);
    expect(plan?.lines?.map((l) => l.name)).toEqual(["fk", "out"]);
    expect(planOf(drawn(DRAW_ALL + 1))).toBeUndefined();
  });

  it("replaces only the file the save dialog gave, and names each schema once with its tables", () => {
    const asked = { ...options, format: markdown, path: " /tmp/a.md ", chosen: "/tmp/a.md" };
    expect(requestOf("c", asked, new Map([["shop", drawn(2)]]))).toMatchObject({
      path: "/tmp/a.md",
      overwrite: true,
      format: SchemaDocumentFormat.MARKDOWN,
      schemas: [{ schema: "shop", relations: [], diagram: { boxes: { length: 3 } } }],
    });
    const tables = [
      { schema: "shop", name: "orders" },
      { schema: "hr", name: "people" },
      { schema: "shop", name: "stock" },
    ];
    const some = requestOf("c", { ...asked, scope: "tables", tables, chosen: "" }, new Map());
    expect(some.overwrite).toBe(false);
    expect(some.schemas?.map((s) => [s.schema, s.relations])).toEqual([
      ["shop", ["orders", "stock"]],
      ["hr", ["people"]],
    ]);
  });
});
