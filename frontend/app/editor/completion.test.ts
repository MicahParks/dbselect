import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { SchemaSchema } from "~/gen/dbselect/v1/catalog_pb";
import { completionSchema } from "./completion";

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
