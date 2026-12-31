import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { SavedQuerySchema } from "~/gen/dbselect/v1/saved_query_pb";
import { offeredOn } from "./saved-queries";

const q = (name: string, connection: string) =>
  create(SavedQuerySchema, { id: name, name, connection });

const on = (savedName: string) => ({ savedName, engine: Engine.POSTGRESQL });

describe("offeredOn", () => {
  const all = [q("zeta", "prod"), q("Alpha", ""), q("beta", "prod"), q("gamma", "staging")];

  it("lists a connection's own and every connection's, by name", () => {
    expect(offeredOn(all, on("prod")).map((s) => s.name)).toEqual(["Alpha", "beta", "zeta"]);
  });

  it("lists every connection's alone where the connection was not saved", () => {
    expect(offeredOn(all, on("")).map((s) => s.name)).toEqual(["Alpha"]);
  });

  it("lists a file on the connections it is for", () => {
    const file = (name: string, connections: string[], kind = "", engine = Engine.UNSPECIFIED) =>
      create(SavedQuerySchema, {
        id: `queries/${name}.sql`,
        name,
        file: { connections, kind, engine },
      });
    const files = [
      file("billing", ["prod", "staging"], "billing"),
      file("other", [], "shop"),
      file("any", ["prod", "staging"]),
      file("redis", ["cache"], "", Engine.REDIS),
    ];
    expect(offeredOn(files, on("prod")).map((s) => s.name)).toEqual(["any", "billing"]);
    expect(offeredOn(files, on("")).map((s) => s.name)).toEqual(["any"]);
  });
});
