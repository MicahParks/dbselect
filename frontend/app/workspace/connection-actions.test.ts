import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  Capability,
  ConnectionSchema,
  Engine,
  SavedConnectionSchema,
} from "~/gen/dbselect/v1/connection_pb";
import { commandsOf, connectionActions, menuOf } from "./connection-actions";
import { WorkspaceStore } from "./store";

const SERVER = [
  Capability.ACTIVITY,
  Capability.CONVERT,
  Capability.DATA_COMPARE,
  Capability.DUMP_RESTORE,
  Capability.ER_DIAGRAM,
  Capability.INDEX_REPORT,
  Capability.READ_ONLY_LOGIN,
  Capability.SCHEMA_COMPARE,
  Capability.SCHEMA_DOCUMENT,
  Capability.SERVER_JOBS,
  Capability.TEST_DATA,
];

function actionsOf(
  init: MessageInitShape<typeof ConnectionSchema>,
  more: { schema?: string; source?: "fields" | "url"; unread?: string } = {},
) {
  const { schema = "app", source = "fields", unread = "" } = more;
  const navigate = vi.fn();
  const ask = { disconnect: vi.fn(), aiLogin: vi.fn(), convertTarget: vi.fn() };
  const actions = connectionActions({
    connection: create(ConnectionSchema, {
      id: "c1",
      engine: Engine.POSTGRESQL,
      capabilities: SERVER,
      database: "shop",
      ...init,
    }),
    saved:
      init.savedName === undefined
        ? undefined
        : create(SavedConnectionSchema, {
            source: source === "url" ? { case: "url", value: "" } : { case: "fields", value: {} },
          }),
    schema,
    unread,
    store: new WorkspaceStore("db"),
    navigate,
    ask,
  });
  return { actions, navigate, ask };
}

/** menu are the menu's lines: a divider as "--", and what is disabled as its name in parentheses, then why. */
const menu = (...of: Parameters<typeof actionsOf>) =>
  menuOf(actionsOf(...of).actions)
    .map((part) =>
      part.map(({ label, disabled, why }) => (disabled ? `(${label}) ${why ?? ""}`.trim() : label)),
    )
    .reduce((lines, part) => [...lines, "--", ...part]);

/** palette are the palette's lines: the name, then the detail. */
const palette = (...of: Parameters<typeof actionsOf>) =>
  commandsOf(actionsOf(...of).actions).map(({ label, detail }) =>
    detail ? `${label} · ${detail}` : label,
  );

beforeEach(() => {
  vi.stubGlobal("window", globalThis);
  vi.stubGlobal("localStorage", { getItem: () => null, setItem: () => {} });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("connectionActions", () => {
  it("offers a saved server all there is, in the menu's order and in the palette's", () => {
    expect(menu({ savedName: "Shop" })).toEqual([
      "ER diagram",
      "Server activity",
      "Scheduled jobs",
      "Index report",
      "Read-only login for AI clients…",
      "--",
      "Compare schemas…",
      "Compare data…",
      "Generate test data…",
      "Save schema snapshot…",
      "Convert a database…",
      "Export as DBML…",
      "Document schema…",
      "Dump…",
      "Restore…",
      "--",
      "Disconnect",
    ]);
    expect(palette({ savedName: "Shop" })).toEqual([
      "New query",
      "ER diagram · app",
      "Server activity",
      "Scheduled jobs",
      "Index report",
      "Document schema… · app",
      "Export as DBML… · app",
      "Compare with a DBML file… · app",
      "Compare with a schema snapshot… · app",
      "Save snapshot of app…",
      "Compare schemas… · app",
      "Compare data… · app",
      "Generate test data · app",
      "Convert a database · app",
      "Dump… · shop",
      "Restore… · shop",
      "Refresh",
      "Read-only login for AI clients…",
      "Disconnect · Shop",
    ]);
  });

  it("says in the menu why an action is off, and leaves it out of the palette", () => {
    const bare = { savedName: "Shop", capabilities: [Capability.DUMP_RESTORE], readOnly: true };
    expect(menu(bare)).toEqual([
      "--",
      "(Compare schemas…) PostgreSQL: dbSelect does not compare this database's schemas.",
      "(Compare data…) PostgreSQL: dbSelect does not compare this database's rows.",
      "(Generate test data…) PostgreSQL: dbSelect does not fill this database with test data.",
      "(Convert a database…) PostgreSQL: dbSelect does not convert this database.",
      "Dump…",
      "(Restore…) This session is read-only.",
      "--",
      "Disconnect",
    ]);
    expect(palette(bare)).toEqual(["New query", "Dump… · shop", "Refresh", "Disconnect · Shop"]);

    const off = (...of: Parameters<typeof actionsOf>) =>
      menu(...of).filter((line) => line.startsWith("("));
    expect(off({ savedName: "Shop", readOnly: true })).toEqual([
      "(Generate test data…) This session is read-only, so nothing is filled from it.",
      "(Convert a database…) This session is read-only, so nothing is converted into it.",
      "(Restore…) This session is read-only.",
    ]);
    expect(off({})).toEqual([
      "(Dump…) Save the connection to dump it.",
      "(Restore…) Save the connection to restore into it.",
    ]);
    expect(off({ savedName: "Shop" }, { source: "url" })).toEqual([
      "(Read-only login for AI clients…) Saved as a URL: edit it into fields.",
    ]);
  });

  it("waits for a schema with all that is done with one", () => {
    const off = menu({ savedName: "Shop" }, { schema: "" }).filter((line) => line.startsWith("("));
    expect(off).toEqual([
      "(ER diagram)",
      "(Generate test data…)",
      "(Save schema snapshot…)",
      "(Export as DBML…)",
      "(Document schema…)",
    ]);
    expect(palette({ savedName: "Shop" }, { schema: "" })).toEqual([
      "New query",
      "Server activity",
      "Scheduled jobs",
      "Index report",
      "Compare with a DBML file…",
      "Compare with a schema snapshot…",
      "Compare schemas…",
      "Compare data…",
      "Convert a database",
      "Dump… · shop",
      "Restore… · shop",
      "Refresh",
      "Read-only login for AI clients…",
      "Disconnect · Shop",
    ]);
  });

  it("offers a dump to compare and to convert once it is read, and never a server's actions", () => {
    const dump = {
      engine: Engine.FILES,
      capabilities: [Capability.DATA_COMPARE],
      files: { files: [{ path: "/shop.sql", dump: true }] },
    };
    const unread = "The dump is still being read.";
    expect(menu(dump, { unread })).toEqual([
      "Save as a connection…",
      "--",
      "(Compare schemas…) Data files: dbSelect does not compare this database's schemas.",
      `(Compare data…) ${unread}`,
      `(Convert to a database…) ${unread}`,
      "--",
      "Close this dump",
    ]);
    const { actions, ask, navigate } = actionsOf(dump);
    expect(menuOf(actions).flat()).toContainEqual(
      expect.objectContaining({ label: "Convert to a database…", disabled: false }),
    );
    actions.convert.run();
    expect(ask.convertTarget).toHaveBeenCalled();
    expect(navigate).not.toHaveBeenCalled();
  });

  it("closes a query across connections, and offers nothing else of a connection", () => {
    const across = { engine: Engine.ACROSS, capabilities: [] };
    expect(menuOf(actionsOf(across).actions).flat()).toMatchObject([{ label: "Close" }]);
    expect(palette(across)).toEqual(["New query", "Refresh", "Close · Across connections"]);
  });

  it("goes where each name says", () => {
    const { actions, navigate } = actionsOf({ savedName: "Shop" });
    const to = (id: keyof typeof actions) => {
      actions[id].run();
      return navigate.mock.lastCall;
    };
    expect(to("diagram")).toEqual(["/c/c1/er/app"]);
    expect(to("activity")).toEqual(["/c/c1/activity"]);
    expect(to("jobs")).toEqual(["/c/c1/jobs"]);
    expect(to("index-report")).toEqual(["/c/c1/index-report"]);
    expect(to("compare")).toEqual(["/c/c1/compare?to=app"]);
    expect(to("compare-data")).toEqual(["/c/c1/compare?to=app&view=data"]);
    expect(to("compare-dbml")).toEqual(["/c/c1/compare?to=app", { state: { file: "dbml" } }]);
    expect(to("compare-snapshot")).toEqual([
      "/c/c1/compare?to=app",
      { state: { file: "snapshot" } },
    ]);
    expect(to("test-data")).toEqual(["/c/c1/test-data/app"]);
    expect(to("convert")).toEqual(["/c/c1/convert?to=app"]);
  });
});
