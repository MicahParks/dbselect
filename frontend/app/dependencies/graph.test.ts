import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  type Dependency,
  DependencyDirection,
  DependencyEvidence,
  DependencyKind,
  type DependencyLevel,
  DependencyLevelSchema,
  DependencyObjectSchema,
  DependencySchema,
} from "~/gen/dbselect/v1/dependency_pb";
import {
  type Asked,
  build,
  edgeLabel,
  edgeText,
  nodeId,
  nodeText,
  sideKey,
  STEP,
  strokeOf,
} from "./graph";
import { place } from "./graph-layout";
import type { Named } from "./model";

const { USED_BY, USES } = DependencyDirection;
const { RECORDED, NAMED } = DependencyEvidence;
const { TABLE, VIEW, FOREIGN_KEY, KEY, INDEX, FUNCTION, TRIGGER } = DependencyKind;

function named(kind: DependencyKind, name: string, table = ""): Named {
  return { kind, schema: "shop", name, table, id: "", type: "" };
}

function dep(object: Named, evidence = RECORDED, note = ""): Dependency {
  return create(DependencySchema, {
    object: create(DependencyObjectSchema, object),
    evidence,
    note,
  });
}

function level(...dependencies: Dependency[]): DependencyLevel {
  return create(DependencyLevelSchema, { dependencies });
}

const orders = named(TABLE, "orders");
const invoices = named(TABLE, "invoices");
const totals = named(VIEW, "order_totals");
const report = named(VIEW, "monthly_report");
const memos = named(FUNCTION, "report_memos");
const key = (id: string, direction: DependencyDirection) => sideKey(id, direction);

/** shop is the lists of a small schema, by the side each is of. */
const shop = new Map<string, DependencyLevel>([
  [
    key(nodeId(orders), USED_BY),
    level(
      dep(named(KEY, "orders_pkey", "orders")),
      dep(named(INDEX, "orders_status", "orders")),
      dep(named(FOREIGN_KEY, "invoices_order_id_fkey", "invoices")),
      dep(totals),
      dep(memos, NAMED),
    ),
  ],
  [key(nodeId(orders), USES), level()],
  [key(nodeId(totals), USED_BY), level(dep(report))],
  [key(nodeId(invoices), USES), level(dep(orders, RECORDED, "through invoices_order_id_fkey"))],
]);

function asked(open: string[] = [], more: Partial<Asked> = {}): Asked {
  return {
    open: new Set(open),
    read: (k) => (shop.has(k) ? { level: shop.get(k) } : undefined),
    shown: new Map(),
    all: false,
    ...more,
  };
}

const names = (objects: { object: Named }[]) => objects.map((n) => n.object.name);

describe("build", () => {
  it("draws a key of another table as the line to that table, and counts a table's own parts in its box", () => {
    const graph = build(orders, asked());
    expect(names(graph.nodes)).toEqual(["orders", "invoices", "order_totals", "report_memos"]);
    expect(names(graph.nodes[0]!.own.map((object) => ({ object })))).toEqual([
      "orders_pkey",
      "orders_status",
    ]);
    const [fk, view, routine] = graph.edges;
    expect([fk!.from, fk!.to]).toEqual([nodeId(invoices), nodeId(orders)]);
    expect([strokeOf(fk!), edgeLabel(fk!)]).toEqual(["part", "foreign key"]);
    expect([strokeOf(view!), edgeLabel(view!)]).toEqual(["recorded", ""]);
    expect([strokeOf(routine!), edgeLabel(routine!)]).toEqual(["named", "named"]);
    expect(edgeText(routine!, memos, orders)).toBe(
      "function shop.report_memos() uses table shop.orders: named in its source, not recorded",
    );
  });

  it("reads further only through a side that is open, and says none found where a list is empty", () => {
    const shut = build(orders, asked());
    expect(names(shut.nodes)).not.toContain("monthly_report");
    expect(shut.nodes[2]!.usedBy?.state).toBe("shut");
    expect(shut.nodes[0]!.uses).toMatchObject({ state: "read", found: 0 });
    expect(nodeText(shut, shut.nodes[0]!, "orders")).toBe(
      "orders, table in shop, which this graph is of. On it: 1 key, 1 index. " +
        "Used by: invoices, order_totals, and report_memos(). Uses: none found.",
    );

    // A name too long for its box is said as it is drawn, then whole.
    expect(nodeText(shut, shut.nodes[2]!, "order_t…")).toBe(
      "order_t…, view shop.order_totals. Uses: orders, and others not read.",
    );

    const open = build(orders, asked([key(nodeId(totals), USED_BY)]));
    expect(names(open.nodes)).toContain("monthly_report");
    expect(open.nodes.find((n) => n.object.name === "order_totals")?.usedBy).toMatchObject({
      state: "read",
      found: 1,
      left: 0,
    });
  });

  it("draws once what both ends list, by its key", () => {
    const graph = build(orders, asked([key(nodeId(invoices), USES)]));
    expect(graph.nodes).toHaveLength(4);
    expect(graph.edges[0]!.ways).toHaveLength(1);
    expect(graph.edges[0]!.ways[0]!.via?.name).toBe("invoices_order_id_fkey");
  });

  it("is reading a side not yet answered, and failed one that was refused", () => {
    const k = key(nodeId(totals), USES);
    const reading = build(orders, asked([k]));
    expect(reading.nodes[2]!.uses?.state).toBe("reading");
    const failed = build(orders, asked([k], { read: (x) => (x === k ? { failure: "denied" } : asked().read(x)) })); // prettier-ignore
    expect(failed.nodes[2]!.uses).toMatchObject({ state: "failed", failure: "denied" });
  });

  it("draws a long list a step at a time, and says how many are left", () => {
    const views = Array.from({ length: STEP + 10 }, (_, i) => dep(named(VIEW, `v${i}`)));
    const long = (more: Partial<Asked>) =>
      build(orders, asked([], { read: (k) => (k === key(nodeId(orders), USED_BY) ? { level: level(...views) } : undefined), ...more })); // prettier-ignore
    const first = long({});
    expect(first.nodes).toHaveLength(STEP + 1);
    expect(first.more).toHaveLength(1);
    expect(first.more[0]!.side).toMatchObject({ found: STEP + 10, left: 10 });
    const next = long({ shown: new Map([[key(nodeId(orders), USED_BY), STEP * 2]]) });
    expect([next.nodes.length, next.more.length]).toEqual([STEP + 11, 0]);
    expect(long({ all: true }).more).toHaveLength(0);
  });

  it("keeps a trigger a box of its own, since it uses things itself", () => {
    const audit = named(TRIGGER, "audit", "orders");
    const graph = build(orders, asked([], { read: (k) => (k === key(nodeId(orders), USED_BY) ? { level: level(dep(audit)) } : undefined) })); // prettier-ignore
    expect(graph.nodes[1]!.object).toMatchObject(audit);
    expect(graph.nodes[1]!.usedBy).toBeUndefined();
    expect(graph.nodes[1]!.uses?.state).toBe("shut");
  });
});

describe("place", () => {
  it("puts each thing to the left of what it uses", () => {
    const graph = build(orders, asked([key(nodeId(totals), USED_BY)]));
    const at = new Map(place(graph).boxes.map((b) => [b.node?.object.name, b.x]));
    expect(at.get("monthly_report")).toBeLessThan(at.get("order_totals")!);
    expect(at.get("order_totals")).toBeLessThan(at.get("orders")!);
    expect(at.get("invoices")).toBeLessThan(at.get("orders")!);
  });

  it("lays out five hundred boxes, a list in its own order from the top", () => {
    const views = Array.from({ length: 500 }, (_, i) => dep(named(VIEW, `v${i}`)));
    const graph = build(orders, asked([], { all: true, read: (k) => (k === key(nodeId(orders), USED_BY) ? { level: level(...views) } : undefined) })); // prettier-ignore
    const layout = place(graph);
    expect(layout.boxes).toHaveLength(501);
    expect(layout.lines).toHaveLength(500);
    const down = layout.boxes.filter((b) => !b.node?.root).sort((a, b) => a.y - b.y);
    expect(down.map((b) => b.node?.object.name)).toEqual(views.map((v) => v.object?.name));
  });

  it("keeps each thing to the left of what it uses among many boxes", () => {
    const views = Array.from({ length: 200 }, (_, i) => dep(named(VIEW, `v${i}`)));
    const lists = new Map([[key(nodeId(orders), USED_BY), { level: level(...views) }]]);
    for (let i = 0; i < 40; i++) {
      const users = [dep(named(VIEW, `w${i}`)), dep(named(VIEW, `v${i * 5 + 1}`))];
      lists.set(key(nodeId(named(VIEW, `v${i * 5}`)), USED_BY), { level: level(...users) });
    }
    const layout = place(build(orders, asked([...lists.keys()], { all: true, read: (k) => lists.get(k) }))); // prettier-ignore
    const at = new Map(layout.boxes.map((b) => [b.id, b]));
    expect(layout.boxes).toHaveLength(241);
    for (const line of layout.lines) {
      const [from, to] = [at.get(line.from)!, at.get(line.to)!];
      expect(from.x + from.width).toBeLessThan(to.x);
    }
  });

  it("ends a long list with the box that stands for the rest of it", () => {
    const views = Array.from({ length: 30 }, (_, i) => dep(named(VIEW, `v${i}`)));
    const graph = build(orders, asked([], { read: (k) => (k === key(nodeId(orders), USED_BY) ? { level: level(...views) } : undefined) })); // prettier-ignore
    const down = place(graph)
      .boxes.filter((b) => !b.node?.root)
      .sort((a, b) => a.y - b.y);
    expect(down.map((b) => b.node?.object.name ?? "more")).toEqual([
      ...views.slice(0, 24).map((v) => v.object?.name),
      "more",
    ]);
  });
});
