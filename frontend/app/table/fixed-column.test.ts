import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import type { StoredColumn } from "~/lib/sql-literal";
import { fixedColumn } from "./fixed-column";

describe("fixedColumn", () => {
  const cases: Record<string, [Engine, Partial<StoredColumn>, boolean]> = {
    "a plain column": [Engine.POSTGRESQL, {}, false],
    "a relational key": [Engine.POSTGRESQL, { name: "id" }, false],
    "a computed column": [Engine.MYSQL, { generated: "n * 2" }, true],
    "an identity that takes no value": [Engine.POSTGRESQL, { identity: "always" }, true],
    "CockroachDB's identity": [Engine.COCKROACHDB, { identity: "always" }, true],
    "an identity that takes one": [Engine.POSTGRESQL, { identity: "by default" }, false],
    "MySQL's counter": [Engine.MYSQL, { identity: "auto_increment" }, false],
    "SQL Server's identity": [Engine.SQLSERVER, { identity: "identity" }, true],
    "SQL Server's rowversion": [Engine.SQLSERVER, { dataType: "timestamp" }, true],
    "a timestamp elsewhere": [Engine.MARIADB, { dataType: "timestamp" }, false],
    "SQL Server's row start": [Engine.SQLSERVER, { beyond: "GENERATED ALWAYS AS ROW START" }, true],
    // Its catalog, as it is read, does not say which identities take a value.
    "Oracle's identity": [Engine.ORACLE, { identity: "identity" }, false],
    "a document's _id": [Engine.MONGODB, { name: "id" }, true],
    "an item's key": [Engine.DYNAMODB, { name: "id" }, true],
    "a field of a document": [Engine.MONGODB, {}, false],
    // A key is renamed.
    "a Redis key": [Engine.REDIS, { name: "id" }, false],
  };
  it.each(Object.entries(cases))("%s", (_, [engine, of, fixed]) => {
    expect(fixedColumn(engine, { name: "n", ...of }, ["id"]) !== "").toBe(fixed);
  });
});
