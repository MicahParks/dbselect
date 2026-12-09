import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { SavedQuerySchema } from "~/gen/dbselect/v1/saved_query_pb";
import { offeredOn } from "./saved-queries";

const q = (name: string, connection: string) =>
  create(SavedQuerySchema, { id: name, name, connection });

describe("offeredOn", () => {
  const all = [q("zeta", "prod"), q("Alpha", ""), q("beta", "prod"), q("gamma", "staging")];

  it("lists a connection's own and every connection's, by name", () => {
    expect(offeredOn(all, "prod").map((s) => s.name)).toEqual(["Alpha", "beta", "zeta"]);
  });

  it("lists every connection's alone where the connection was not saved", () => {
    expect(offeredOn(all, "").map((s) => s.name)).toEqual(["Alpha"]);
  });
});
