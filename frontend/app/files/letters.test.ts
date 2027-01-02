import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ConnectionSchema, Engine, SavedConnectionSchema } from "~/gen/dbselect/v1/connection_pb";
import { openLetters, savedLetters } from "./letters";

function open(...files: { path: string; dump?: boolean; backup?: object; workbook?: object }[]) {
  return create(ConnectionSchema, { engine: Engine.FILES, files: { files } });
}

function saved(...paths: string[]) {
  return create(SavedConnectionSchema, {
    engine: Engine.FILES,
    source: {
      case: "fields",
      value: {
        engine: Engine.FILES,
        target: { case: "files", value: { files: paths.map((path) => ({ path })) } },
      },
    },
  });
}

describe("a file connection's letters", () => {
  it.each([
    ["a CSV file", open({ path: "/d/orders.csv" }), "CS"],
    ["a workbook", open({ path: "/d/refunds.xlsx" }), "XL"],
    ["an OpenDocument workbook", open({ path: "C:\\d\\refunds.ods", workbook: {} }), "OD"],
    ["a workbook by how it is read", open({ path: "/d/refunds", workbook: {} }), "XL"],
    ["JSON lines", open({ path: "/d/events.ndjson" }), "JS"],
    ["a dBASE file", open({ path: "/d/PARCELS.DBF" }), "DF"],
    ["a dump, whatever its name", open({ path: "/b/shop.csv", dump: true }), "DU"],
    ["a backup", open({ path: "/b/shop.bak", dump: true, backup: {} }), "BA"],
    ["a data file of another name", open({ path: "/d/orders.bak" }), "CS"],
    ["two of a kind", open({ path: "/d/a.csv" }, { path: "/d/b.tsv" }), "CS"],
    ["several kinds", open({ path: "/d/a.csv" }, { path: "/d/b.xlsx" }), "FI"],
  ])("are %s's", (_, connection, want) => {
    expect(openLetters(connection)).toBe(want);
  });

  it.each([
    ["a workbook", saved("/d/refunds.xlsx"), "XL"],
    ["a packed dump", saved("/b/shop.sql.gz"), "DU"],
    ["a packed CSV file", saved("/d/orders.csv.gz"), "CS"],
    ["a dump's folder", saved("/b/nightly.d/2026-09-01"), "DU"],
    ["a striped backup", saved("/b/shop_1.bak", "/b/shop_2.bak"), "BA"],
    ["none yet", saved(), "FI"],
  ])("are %s's by its name, saved", (_, connection, want) => {
    expect(savedLetters(connection)).toBe(want);
  });

  it("are the engine's for a server", () => {
    expect(openLetters(create(ConnectionSchema, { engine: Engine.POSTGRESQL }))).toBe("PG");
  });
});
