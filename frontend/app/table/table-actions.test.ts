import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it, vi } from "vitest";

import { RelationDetailsSchema, RelationKind } from "~/gen/dbselect/v1/catalog_pb";
import { Capability, ConnectionSchema, Engine } from "~/gen/dbselect/v1/connection_pb";
import { OpenFileSchema } from "~/gen/dbselect/v1/files_pb";
import { commandsOf, tableActions } from "./table-actions";

const SERVER = [
  Capability.CONVERT,
  Capability.DATA_COMPARE,
  Capability.DUMP_RESTORE,
  Capability.ER_DIAGRAM,
  Capability.SCHEMA_DOCUMENT,
  Capability.TEST_DATA,
];

function actionsOf({
  connection,
  kind = RelationKind.TABLE,
  file,
  unread = "",
}: {
  connection?: MessageInitShape<typeof ConnectionSchema>;
  kind?: RelationKind;
  file?: MessageInitShape<typeof OpenFileSchema>;
  unread?: string;
}) {
  const runs = {
    query: vi.fn(),
    diagram: vi.fn(),
    document: vi.fn(),
    dump: vi.fn(),
    fill: vi.fn(),
    compare: vi.fn(),
    compareFile: vi.fn(),
    readAs: vi.fn(),
    addTable: vi.fn(),
    removeTable: vi.fn(),
    reopen: vi.fn(),
    close: vi.fn(),
    convert: vi.fn(),
    copy: vi.fn(),
  };
  const actions = tableActions({
    connection: create(ConnectionSchema, {
      engine: Engine.POSTGRESQL,
      capabilities: SERVER,
      savedName: "Shop",
      ...connection,
    }),
    relation: create(RelationDetailsSchema, { schema: "app", name: "orders", kind }),
    file: file && create(OpenFileSchema, file),
    dumps: true,
    unread,
    runs,
  });
  return { actions, runs };
}

/** menu are the menu's lines, what is off in parentheses. */
const menu = (...of: Parameters<typeof actionsOf>) =>
  actionsOf(...of).actions.map(({ label, hint, off }) =>
    off ? `(${label}) ${hint}` : `${label} ${hint}`,
  );

const palette = (...of: Parameters<typeof actionsOf>) =>
  commandsOf(actionsOf(...of).actions, "app.orders").map(({ label, detail }) => [label, detail]);

describe("tableActions", () => {
  it("offers a server's table all there is, in one order in the menu and the palette", () => {
    expect(menu({})).toEqual([
      "Query this table a SELECT in a new tab",
      "ER diagram centered on this table",
      "Document this table… as HTML or Markdown",
      "Dump… with the database's own tool",
      "Generate test data… made-up rows, added to it",
      "Compare data… with another schema's",
      "Compare with a file… CSV, Excel, JSON, a dump, or a backup",
      "Convert to another database… this table, or its schema",
      'Copy name "app"."orders"',
    ]);
    expect(palette({})).toEqual([
      ["Query this table", "app.orders"],
      ["ER diagram of this table", "app.orders"],
      ["Document this table…", "app.orders"],
      ["Dump…", "app.orders"],
      ["Compare data…", "app.orders"],
      ["Compare with a file…", "app.orders"],
      ["Copy name", '"app"."orders"'],
    ]);
  });

  it("offers a file what is done with a file", () => {
    const file = { file: { path: "/data/orders.xlsx" }, sheet: { name: "Orders" } };
    const connection = { engine: Engine.FILES, capabilities: [Capability.DATA_COMPARE] };
    expect(menu({ connection, file })).toEqual([
      "Query this table a SELECT in a new tab",
      "Compare… with another file or a table",
      "Read as… another range or header",
      "Add a table… of a range",
      "Remove this table the file is not touched",
      "Open it again as it is on disk now",
      "Close file closes it here; the file is not touched",
      "Convert to another database… this table, or its schema",
      'Copy name "orders"',
    ]);
    expect(palette({ connection, file }).slice(1)).toEqual([
      ["Compare data…", "app.orders"],
      ["Read as…", "app.orders"],
      ["Add a table from this file…", "of a range"],
      ["Close file", "app.orders"],
      ["Copy name", '"orders"'],
    ]);
  });

  it("turns off what cannot be done now, with why, and leaves it out of the palette", () => {
    const connection = { savedName: "", readOnly: true };
    expect(
      menu({ connection, unread: "still read" }).filter((line) => line.startsWith("(")),
    ).toEqual([
      "(Dump…) save the connection to dump it",
      "(Generate test data…) this session is read-only",
      "(Compare data…) still read",
      "(Compare with a file…) CSV, Excel, JSON, a dump, or a backup",
    ]);
    expect(palette({ connection, unread: "still read" }).map(([label]) => label)).toEqual([
      "Query this table",
      "ER diagram of this table",
      "Document this table…",
      "Copy name",
    ]);
  });

  it("offers a view nothing that takes a table's own rows", () => {
    const labels = actionsOf({ kind: RelationKind.VIEW }).actions.map((a) => a.id);
    expect(labels).toEqual(["query", "document", "dump", "convert", "copy-name"]);
  });

  it("names a table as its database's language does", () => {
    const run = (engine: Engine, id: string) => {
      const { actions, runs } = actionsOf({ connection: { engine } });
      actions.find((a) => a.id === id)?.run();
      return runs;
    };
    expect(run(Engine.MYSQL, "query").query).toHaveBeenCalledWith("SELECT * FROM `app`.`orders`");
    expect(run(Engine.MONGODB, "copy-name").copy).toHaveBeenCalledWith("orders");
    expect(run(Engine.REDIS, "copy-name").copy).not.toHaveBeenCalled();
  });
});
