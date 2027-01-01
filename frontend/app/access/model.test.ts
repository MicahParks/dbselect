import { create } from "@bufbuild/protobuf";
import { expect, test } from "vitest";

import { AccessFileSchema } from "~/gen/dbselect/v1/access_pb";
import { isAccessPath, left } from "./model";

test("a file's name says it is an Access database", () => {
  for (const path of ["C:\\data\\Shop.MDB", "/srv/shop.accdb", "~/old.mde"]) {
    expect(isAccessPath(path), path).toBe(true);
  }
  for (const path of ["/srv/shop.db", "/srv/accdb", "/srv/shop.mdb.gz"]) {
    expect(isAccessPath(path), path).toBe(false);
  }
});

test("what only Access opens is counted", () => {
  expect(left(create(AccessFileSchema, { forms: 4, macros: 1 }))).toEqual(["4 forms", "1 macro"]);
  expect(left(create(AccessFileSchema, {}))).toEqual([]);
});
