import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  PackageSchema,
  RelationSchema,
  RoutineSchema,
  SchemaSchema,
} from "~/gen/dbselect/v1/catalog_pb";
import { filterSchemas } from "./catalog-filter";

const schemas = [
  create(SchemaSchema, {
    name: "APP",
    relations: [create(RelationSchema, { name: "PEOPLE" })],
    packages: [
      create(PackageSchema, {
        name: "TOOLS",
        routines: [
          create(RoutineSchema, { name: "ADD_ONE" }),
          create(RoutineSchema, { name: "PING" }),
        ],
      }),
      create(PackageSchema, {
        name: "BILLING",
        routines: [create(RoutineSchema, { name: "PING_PEOPLE" })],
      }),
    ],
  }),
  create(SchemaSchema, { name: "TOOLBOX" }),
];

function names(needle: string) {
  return filterSchemas(schemas, needle).map((s) => ({
    schema: s.name,
    relations: s.relations.map((r) => r.name),
    packages: s.packages.map((p) => `${p.name}(${p.routines.map((r) => r.name).join(",")})`),
  }));
}

describe("filterSchemas", () => {
  it("keeps a package the needle names whole", () => {
    expect(names("tool")).toEqual([
      { schema: "APP", relations: [], packages: ["TOOLS(ADD_ONE,PING)"] },
      { schema: "TOOLBOX", relations: [], packages: [] },
    ]);
  });

  it("keeps a package's routines the needle names", () => {
    expect(names("ping")).toEqual([
      { schema: "APP", relations: [], packages: ["TOOLS(PING)", "BILLING(PING_PEOPLE)"] },
    ]);
    expect(names("people")).toEqual([
      { schema: "APP", relations: ["PEOPLE"], packages: ["BILLING(PING_PEOPLE)"] },
    ]);
  });

  it("keeps a schema the needle names whole where it names nothing in it", () => {
    expect(names("app")).toEqual([
      {
        schema: "APP",
        relations: ["PEOPLE"],
        packages: ["TOOLS(ADD_ONE,PING)", "BILLING(PING_PEOPLE)"],
      },
    ]);
    expect(names("")).toHaveLength(2);
    expect(names("nothing")).toEqual([]);
  });
});
