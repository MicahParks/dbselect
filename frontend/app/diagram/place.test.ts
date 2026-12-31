import { describe, expect, it } from "vitest";

import { type Key, layout, type Listed, ROW } from "./layout";
import { freeSpot, hit, middle, placeOver, straight, toward } from "./place";

const table = (name: string, ...columns: string[]): Listed => ({
  id: name,
  name,
  designed: true,
  others: 0,
  columns: columns.map((c) => ({ id: c, name: c, dataType: "int", primaryKey: c === "id" })),
});
const key = (from: string, column: string, to: string, id?: number): Key => ({
  id,
  name: `${from}_${column}`,
  table: from,
  columns: [column],
  referencedSchema: "",
  referencedTable: to,
  referencedColumns: ["id"],
});
const tables = [table("people", "id"), table("pets", "id", "owner_id"), table("toys", "id", "owner_id")]; // prettier-ignore
const keys = [key("pets", "owner_id", "people"), key("toys", "owner_id", "people")];
const base = layout(tables, keys);
const none = new Map();

describe("placeOver", () => {
  it("is the layout itself while nothing changed", () => {
    expect(placeOver(base, tables, keys, none)).toMatchObject({
      nodes: base.nodes,
      edges: base.edges,
      width: base.width,
      height: base.height,
    });
  });

  it("keeps every box in place when one is added, and joins it to them", () => {
    const at = new Map([["books", { x: 600, y: 40 }]]);
    const books = table("books", "id", "owner_id");
    const drawn = placeOver(base, [...tables, books], [...keys, key("books", "owner_id", "people", 1)], at); // prettier-ignore
    expect(drawn.nodes.slice(0, 3)).toEqual(base.nodes);
    expect(drawn.nodes[3]).toMatchObject({ id: "books", x: 600, y: 40 });
    expect(drawn.edges.slice(0, 2)).toEqual(base.edges);
    expect(drawn.edges[2]?.points[0]?.x).toBe(600);
    expect(drawn.width).toBeGreaterThan(base.width);
  });

  it("moves down only the box that one grown over it would cover", () => {
    const [upper, lower] = base.nodes.filter((n) => n.id !== "people").sort((a, b) => a.y - b.y);
    const grown = tables.map((t) =>
      t.name === upper!.id
        ? table(t.name, "id", "owner_id", ...Array.from({ length: 12 }, (_, i) => `c${i}`))
        : t,
    );
    const drawn = placeOver(base, grown, keys, none);
    const of = (id: string) => drawn.nodes.find((n) => n.id === id)!;
    expect(of(upper!.id)).toMatchObject({ x: upper!.x, y: upper!.y });
    expect(of(upper!.id).height).toBe(upper!.height + 12 * ROW);
    expect(of(lower!.id).y).toBeGreaterThanOrEqual(upper!.y + of(upper!.id).height);
    expect(of("people")).toEqual(base.nodes.find((n) => n.id === "people"));
  });

  it("brings the stub of another schema's table with a new key to it", () => {
    const abroad = { ...key("pets", "owner_id", "users", 1), referencedSchema: "auth" };
    const drawn = placeOver(base, tables, [...keys, abroad], none);
    expect(drawn.nodes.at(-1)).toMatchObject({ id: "auth.users", schema: "auth", name: "users" });
    expect(drawn.edges.at(-1)?.to).toBe("auth.users");
  });
});

describe("straight", () => {
  const box = (x: number, y: number) => ({ x, y, width: 100, height: 50 });
  it("leaves the side that faces the other box, or goes round two in one column", () => {
    expect(straight(box(0, 0), 10, box(300, 0), 20).map((p) => p.x)).toEqual([100, 200, 200, 300]);
    expect(straight(box(300, 0), 10, box(0, 0), 20).map((p) => p.x)).toEqual([300, 200, 200, 100]);
    expect(straight(box(0, 0), 10, box(20, 200), 20).map((p) => p.x)).toEqual([100, 144, 144, 120]);
  });
});

describe("freeSpot", () => {
  it("is the point itself on empty paper, and beside what is there otherwise", () => {
    const size = { width: 100, height: 50 };
    expect(freeSpot([], size, { x: 500, y: 300 })).toEqual({ x: 450, y: 275 });
    const other = { x: 450, y: 275, ...size };
    const spot = freeSpot([other], size, { x: 500, y: 300 });
    const clear =
      spot.x >= other.x + 124 || spot.x + 124 <= other.x || spot.y >= other.y + 74 || spot.y + 74 <= other.y; // prettier-ignore
    expect(clear).toBe(true);
  });
});

describe("middle", () => {
  it("is on the line, whatever its corners", () => {
    const at = (...xs: number[]) => middle(xs.map((x) => ({ x, y: 0 }))).x;
    expect([at(0, 10), at(0, 10, 20), at(0, 10, 20, 30), at(0, 4, 8, 12, 16)]).toEqual([5, 10, 15, 10]); // prettier-ignore
  });
});

describe("hit", () => {
  it("is the box and the row under a point, or nothing on paper", () => {
    const pets = base.nodes.find((n) => n.id === "pets")!;
    const at = (y: number) => hit(base, { x: pets.x + 5, y: pets.y + y });
    expect(at(5)).toEqual({ table: "pets", column: undefined });
    expect(at(28 + ROW + 5)).toEqual({ table: "pets", column: "owner_id" });
    expect(hit(base, { x: -5, y: -5 })).toBeUndefined();
  });
});

describe("toward", () => {
  const box = (id: string, x: number, y: number) => ({ id, schema: "", name: id, x, y, width: 100, height: 50 }); // prettier-ignore
  const nodes = [box("a", 0, 0), box("b", 300, 0), box("c", 0, 200), box("d", 300, 200)];
  it("goes to the nearest box that way, and nowhere past the last", () => {
    expect(toward(nodes, "a", "ArrowRight")).toBe("b");
    expect(toward(nodes, "a", "ArrowDown")).toBe("c");
    expect(toward(nodes, "d", "ArrowLeft")).toBe("c");
    expect(toward(nodes, "a", "ArrowLeft")).toBeUndefined();
  });
});
