import { create } from "@bufbuild/protobuf";
import { describe, expect, it, vi } from "vitest";

import { Engine, SavedConnectionSchema } from "~/gen/dbselect/v1/connection_pb";
import { DatabaseListSchema } from "~/gen/dbselect/v1/database_list_pb";
import { heldIn, listedAs, offeredLists } from "./database-lists";

vi.mock("./api", () => ({}));

const list = (name: string, ...connections: string[]) =>
  create(DatabaseListSchema, {
    id: name,
    name,
    databases: connections.map((c) => ({ connection: c })),
  });

describe("saved lists of databases", () => {
  it("are offered to a tab whose kind of database they hold, or once all they name is gone", () => {
    const saved = [
      create(SavedConnectionSchema, { name: "pg", engine: Engine.POSTGRESQL }),
      create(SavedConnectionSchema, { name: "my", engine: Engine.MYSQL }),
    ];
    const lists = [list("tenants", "my"), list("Regions", "pg", "gone"), list("all", "gone")];
    const names = (engine: Engine) => offeredLists(lists, saved, engine).map((l) => l.name);
    expect(names(Engine.POSTGRESQL)).toEqual(["all", "Regions"]);
    expect(names(Engine.MARIADB)).toEqual(["all", "tenants"]);
  });
  it("name the tab's own databases by its saved connection, and give them back", () => {
    const on = [
      { connection: "", database: "" },
      { connection: "", database: "b" },
      { connection: "other", database: "" },
    ];
    const listed = listedAs(on, "main")!;
    expect(listed.map((d) => d.connection)).toEqual(["main", "main", "other"]);
    const saved = create(DatabaseListSchema, { databases: listed });
    expect(heldIn(saved, "main")).toEqual(on);
    expect(heldIn(saved, "other")[2]).toEqual({ connection: "", database: "" });
    expect(listedAs(on, "")).toBeUndefined();
    expect(listedAs(on.slice(2), "")).toHaveLength(1);
  });
});
