import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  DiagramColumnSchema,
  DiagramForeignKeySchema,
  DiagramTableSchema,
  type DiagramForeignKey,
  type DiagramTable,
} from "~/gen/dbselect/v1/diagram_pb";

import { DRAW_ALL, ROW, layout, listed, matches, neighbours, path, shown, target } from "./layout";

/** table is a table of these columns in order, its primary key the one named id. */
function table(name: string, ...columns: string[]): DiagramTable {
  return create(DiagramTableSchema, {
    name,
    columns: columns.map((c) =>
      create(DiagramColumnSchema, { name: c, dataType: "int", primaryKey: c === "id" }),
    ),
  });
}

function key(from: string, column: string, to: string, referencedSchema = ""): DiagramForeignKey {
  return create(DiagramForeignKeySchema, {
    name: `${from}_${column}`,
    table: from,
    columns: [column],
    referencedSchema,
    referencedTable: to,
    referencedColumns: ["id"],
  });
}

const tables = [
  table("people", "id", "name", "mentor_id"),
  table("pets", "id", "owner_id", "name", "born"),
  table("visits", "at", "region_id", "id", "pet_id"),
  table("lonely", "id"),
];
const keys = [
  key("people", "mentor_id", "people"),
  key("pets", "owner_id", "people"),
  key("visits", "pet_id", "pets"),
  key("visits", "region_id", "regions", "geo"),
];

describe("what a box lists", () => {
  it("lists the primary key's columns and every foreign key's, in ordinal order, and counts the rest", () => {
    expect(
      listed(tables, keys).map((t) => [t.name, t.columns.map((c) => c.name), t.others]),
    ).toEqual([
      ["people", ["id", "mentor_id"], 1],
      ["pets", ["id", "owner_id"], 2],
      // A key that leaves the schema is a key of the table too.
      ["visits", ["region_id", "id", "pet_id"], 1],
      ["lonely", ["id"], 0],
    ]);
  });

  it("lists a column once that several keys hold, and none of a table without a key", () => {
    const links = table("links", "id", "pet_id", "note");
    const held = [
      key("links", "id", "pets"),
      key("links", "pet_id", "pets"),
      key("links", "pet_id", "people"),
    ];
    expect(listed([links], held)[0]).toMatchObject({ others: 1 });
    expect(listed([links], held)[0]?.columns.map((c) => c.name)).toEqual(["id", "pet_id"]);
    // Another table's key over a column of the same name is not this table's.
    expect(listed([table("notes", "pet_id", "note")], held)).toEqual([
      { name: "notes", columns: [], others: 2 },
    ]);
  });

  it("sizes a box by the columns it lists and a line for the rest", () => {
    const l = layout(listed(tables, keys), keys);
    const height = (id: string) => l.nodes.find((n) => n.id === id)?.height ?? 0;
    expect(height("pets") - height("lonely")).toBe(2 * ROW);
    expect(height("visits") - height("pets")).toBe(ROW);
  });
});

describe("layout", () => {
  it("places every table and a stub for another schema's, with no box overlapping another", () => {
    const l = layout(listed(tables, keys), keys);
    expect(l.nodes.map((n) => n.id).sort()).toEqual([
      "geo.regions",
      "lonely",
      "people",
      "pets",
      "visits",
    ]);
    const stub = l.nodes.find((n) => n.id === "geo.regions");
    expect([stub?.schema, stub?.name, stub?.table]).toEqual(["geo", "regions", undefined]);
    for (const a of l.nodes) {
      for (const b of l.nodes) {
        if (a === b) continue;
        const apart =
          a.x + a.width <= b.x ||
          b.x + b.width <= a.x ||
          a.y + a.height <= b.y ||
          b.y + b.height <= a.y;
        expect(apart, `${a.id} and ${b.id}`).toBe(true);
      }
    }
    expect(l.edges.map((e) => `${e.from}>${e.to}`).sort()).toEqual([
      "people>people",
      "pets>people",
      "visits>geo.regions",
      "visits>pets",
    ]);
    expect(l.edges.every((e) => e.points.length > 0)).toBe(true);
    expect(l.width).toBeGreaterThan(0);
  });

  it("leaves out a key to a table not drawn", () => {
    const l = layout(listed([table("visits", "id", "pet_id")], keys), keys.slice(2, 3));
    expect(l.nodes.map((n) => n.id)).toEqual(["visits"]);
    expect(l.edges).toEqual([]);
  });

  it("writes a path through an edge's points", () => {
    expect(
      path([
        { x: 1, y: 2 },
        { x: 3.25, y: 4 },
      ]),
    ).toBe("M1.0,2.0 L3.3,4.0");
    expect(target(keys[3]!)).toBe("geo.regions");
  });
});

describe("what is drawn", () => {
  it("finds the tables one key away, either way, in the schema alone", () => {
    expect([...neighbours("pets", keys)].sort()).toEqual(["people", "visits"]);
    expect([...neighbours("people", keys)]).toEqual(["pets"]);
    expect([...neighbours("lonely", keys)]).toEqual([]);
  });

  it("draws every table of a small schema, and a centre and its neighbours when one is picked", () => {
    expect(shown(tables, keys, undefined, new Set())).toBe(tables);
    expect(shown(tables, keys, "visits", new Set()).map((t) => t.name)).toEqual(["pets", "visits"]);
    expect(shown(tables, keys, "visits", new Set(["pets"])).map((t) => t.name)).toEqual([
      "people",
      "pets",
      "visits",
    ]);
  });

  it("draws nothing of a large schema until a table is picked", () => {
    const many = Array.from({ length: DRAW_ALL + 1 }, (_, i) => table(`t${i}`, "id"));
    expect(shown(many, [], undefined, new Set())).toEqual([]);
    expect(shown(many, [], "t3", new Set()).map((t) => t.name)).toEqual(["t3"]);
  });

  it("matches a table by its name or a listed column, in any case, and not by a column it only counts", () => {
    const pets = listed(tables, keys)[1]!;
    expect(matches(pets, "PET")).toBe(true);
    expect(matches(pets, "owner")).toBe(true);
    expect(matches(pets, "born")).toBe(false);
    expect(matches(pets, "visit")).toBe(false);
    expect(matches(pets, " ")).toBe(true);
  });
});
