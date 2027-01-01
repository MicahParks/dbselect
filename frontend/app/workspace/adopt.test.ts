import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ConnectionSchema, Engine, SavedConnectionSchema } from "~/gen/dbselect/v1/connection_pb";
import { adopt } from "./adopt";

let storage: Map<string, string>;
beforeEach(() => {
  storage = new Map();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
    removeItem: (key: string) => storage.delete(key),
  });
});
afterEach(() => vi.unstubAllGlobals());

const old = "app@localhost:5432/shop";
const tabs = `dbselect.workspace.${old}`;
const history = `dbselect.history.${old}`;
const over = (host: string) => ({
  tabs: `${tabs} over ${host}`,
  history: `${history} over ${host}`,
});
const opened = (sshHost: string, savedName = sshHost) =>
  create(ConnectionSchema, {
    id: sshHost,
    savedName,
    engine: Engine.POSTGRESQL,
    username: "app",
    host: "localhost",
    port: 5432,
    database: "shop",
    sshHost,
  });
type Server = Partial<{ host: string; port: number; username: string; database: string }>;
const entry = (name: string, server: Server = {}) => {
  const value = { host: "localhost", port: 5432, username: "app", database: "shop", ...server };
  const source: MessageInitShape<typeof SavedConnectionSchema>["source"] = {
    case: "fields",
    value: { engine: Engine.POSTGRESQL, target: { case: "server", value } },
  };
  return create(SavedConnectionSchema, { name, engine: Engine.POSTGRESQL, source });
};
const keep = () => {
  storage.set(tabs, "tabs");
  storage.set(history, "history");
};

describe("adopt", () => {
  it("moves the tabs and the history of an address that one connection goes to", async () => {
    keep();
    const saved = [entry("staging"), entry("other", { database: "crm" })];
    await adopt(opened("staging"), [opened("staging")], () => Promise.resolve(saved));
    expect(Object.fromEntries(storage)).toEqual({
      [over("staging").tabs]: "tabs",
      [over("staging").history]: "history",
    });
  });
  it("moves tabs that the storage has no room for twice", async () => {
    keep();
    const room = [...storage].reduce((n, [key, value]) => n + key.length + value.length, 0) + 40;
    const full = new Map(storage);
    vi.stubGlobal("localStorage", {
      getItem: (key: string) => full.get(key) ?? null,
      setItem: (key: string, value: string) => {
        const held = [...full].reduce((n, [k, v]) => n + (k === key ? 0 : k.length + v.length), 0);
        if (held + key.length + value.length > room) throw new Error("QuotaExceededError");
        full.set(key, value);
      },
      removeItem: (key: string) => full.delete(key),
    });
    await adopt(opened("staging"), [opened("staging")], () => Promise.resolve([entry("staging")]));
    expect(Object.fromEntries(full)).toEqual({
      [over("staging").tabs]: "tabs",
      [over("staging").history]: "history",
    });
  });
  it("copies the tabs alone where another connection may go to the address", async () => {
    const others = [entry("prod"), entry("prod", { port: 0, username: "" })];
    for (const other of others) {
      storage.clear();
      keep();
      await adopt(opened("staging"), [], () => Promise.resolve([entry("staging"), other]));
      expect(Object.fromEntries(storage)).toEqual({
        [tabs]: "tabs",
        [history]: "history",
        [over("staging").tabs]: "tabs",
      });
    }
  });
  it("takes nothing twice, nothing for a connection that is not over SSH, and no guess for a list unread", async () => {
    keep();
    storage.set(over("staging").tabs, "newer");
    const unread = () => Promise.reject(new Error("no list"));
    await adopt(opened("staging"), [], unread);
    await adopt(opened(""), [], unread);
    expect(storage.get(over("staging").tabs)).toBe("newer");
    await adopt(opened("prod"), [], unread);
    expect(storage.get(over("prod").tabs)).toBe("tabs");
    expect(storage.has(over("prod").history)).toBe(false);
    expect(storage.size).toBe(4);
  });
});
