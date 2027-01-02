import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { RelationKind, SchemaSchema } from "~/gen/dbselect/v1/catalog_pb";
import { packageIcon, relationIcons, routineIcon, tabIcon } from "./kind-icons";

const schemas = [
  create(SchemaSchema, {
    name: "ERP",
    relations: [
      { name: "ORDERS", kind: RelationKind.TABLE },
      { name: "OPEN_ORDERS", kind: RelationKind.VIEW },
      { name: "DAILY_SALES", kind: RelationKind.MATERIALIZED_VIEW },
    ],
    routines: [{ name: "TAX", id: "TAX" }],
    packages: [{ name: "INVOICING" }],
  }),
];

describe("tabIcon", () => {
  it.each([
    ["a table", "ORDERS", RelationKind.TABLE],
    ["a view", "OPEN_ORDERS", RelationKind.VIEW],
    ["a materialized view", "DAILY_SALES", RelationKind.MATERIALIZED_VIEW],
    ["a table the catalog does not list", "GONE", RelationKind.TABLE],
  ])("is %s's own", (_, name, kind) => {
    const tab = { id: name, kind: "table" as const, schema: "ERP", name };
    expect(tabIcon(tab, schemas)).toBe(relationIcons[kind]);
  });

  it("is a package's for a package, and a function's for a routine", () => {
    const tab = { kind: "routine" as const, schema: "ERP", title: "" };
    expect(tabIcon({ ...tab, id: "p", routineId: "INVOICING" }, schemas)).toBe(packageIcon);
    expect(tabIcon({ ...tab, id: "f", routineId: "TAX" }, schemas)).toBe(routineIcon);
    expect(tabIcon({ ...tab, id: "p", routineId: "INVOICING" }, undefined)).toBe(routineIcon);
  });
});
