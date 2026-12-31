import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { BackendActivitySchema } from "~/gen/dbselect/v1/activity_pb";
import { chainsOf, compareSessions, drawnOf, sessionOf, type Session, type Sort } from "./activity";

const BY_STATE: Sort = { key: "state", down: false };

function session(pid: number, state: string, blockedBy: number[] = []): Session {
  return sessionOf(
    create(BackendActivitySchema, {
      pid: BigInt(pid),
      state,
      client: true,
      blockedBy: blockedBy.map(BigInt),
    }),
    0,
  );
}

function ordered(sessions: Session[], sort = BY_STATE): bigint[] {
  const chains = chainsOf(sessions);
  return [...sessions].sort((a, b) => compareSessions(a, b, sort, chains)).map((s) => s.pid);
}

describe("chainsOf", () => {
  it("places a holder, its waiter, and a schema change behind both", () => {
    const sessions = [
      session(30, "active", [10, 20]),
      session(20, "active", [10]),
      session(10, "idle in transaction"),
      session(40, "active"),
    ];
    const chains = chainsOf(sessions);
    const at = (pid: bigint) => chains.get(sessions.find((s) => s.pid === pid)!.key);
    expect(at(10n)).toMatchObject({ blocking: 2, depth: 0, holders: [] });
    expect(at(20n)).toMatchObject({ blocking: 1, depth: 1 });
    expect(at(30n)).toMatchObject({ blocking: 0, depth: 2 });
    expect(at(30n)?.holders.map((h) => h.pid)).toEqual([10n, 20n]);
    expect(at(30n)?.root.pid).toBe(10n);
    expect(at(40n)).toBeUndefined();
  });

  it("places sessions listed by a string id, which have no pid", () => {
    const listed = (queryId: string, state: string, blockedByQueryIds: string[] = []) =>
      sessionOf(
        create(BackendActivitySchema, { queryId, state, client: true, blockedByQueryIds }),
        0,
      );
    const last = "18f63434b18e29a2";
    const first = "18f63434b16db4f9";
    const holder = "18f63434b1229a50";
    const sessions = [
      listed(last, "active", [holder, first]),
      listed(first, "active", [holder]),
      listed(holder, "idle"),
      listed("18f63434b1a2fc18", "active"),
    ];
    const chains = chainsOf(sessions);
    const at = (id: string) => chains.get(sessions.find((s) => s.id === id)!.key);
    expect(chains.size).toBe(3);
    expect(at(holder)).toMatchObject({ blocking: 2, depth: 0, holders: [] });
    expect(at(last)).toMatchObject({ blocking: 0, depth: 2 });
    expect(at(last)?.holders.map((h) => h.id)).toEqual([holder, first]);
    expect(at(last)?.root.id).toBe(holder);
  });

  it("leaves out a holder that is not listed, and a session that names itself", () => {
    const sessions = [session(20, "active", [99]), session(30, "active", [30])];
    expect(chainsOf(sessions).size).toBe(0);
  });

  it("ends on sessions that wait for each other", () => {
    const sessions = [
      session(1, "active", [2]),
      session(2, "active", [1]),
      session(3, "active", [1]),
    ];
    const blocking = [...chainsOf(sessions).values()].map((c) => c.blocking);
    expect(blocking).toEqual([2, 2, 0]);
  });

  it("names no chain on an engine that lists no lock waits", () => {
    expect(chainsOf([session(1, "active"), session(2, "idle")]).size).toBe(0);
  });
});

describe("compareSessions", () => {
  it("puts each root blocker first, its waiters after it, before the other running sessions", () => {
    const sessions = [
      session(5, "active"),
      session(30, "active", [10, 20]),
      session(60, "active", [50]),
      session(7, "idle"),
      session(20, "active", [10]),
      session(50, "idle in transaction"),
      session(10, "idle in transaction"),
      session(8, "idle in transaction"),
    ];
    expect(ordered(sessions)).toEqual([10n, 20n, 30n, 50n, 60n, 5n, 8n, 7n]);
  });

  it("keeps a chain's order when the states are sorted the other way", () => {
    const sessions = [
      session(7, "idle"),
      session(20, "active", [10]),
      session(10, "idle"),
      session(5, "active"),
    ];
    expect(ordered(sessions, { key: "state", down: true })).toEqual([7n, 5n, 10n, 20n]);
  });

  it("sorts by state alone without the lock waits", () => {
    const sessions = [session(7, "idle"), session(8, "idle in transaction"), session(5, "active")];
    expect(sessions.sort((a, b) => compareSessions(a, b, BY_STATE)).map((s) => s.pid)).toEqual([
      5n,
      8n,
      7n,
    ]);
  });

  it("sorts by id whatever waits", () => {
    const sessions = [session(20, "active", [10]), session(5, "active"), session(10, "idle")];
    expect(ordered(sessions, { key: "name", down: false })).toEqual([5n, 10n, 20n]);
  });
});

describe("drawnOf", () => {
  it.each([
    ["4242", ["", "4242", ""]],
    ["9223372036854775807", ["", "9223372036854775807", ""]],
    ["1204,51877", ["", "1204,51877", ""]],
    ["18f63508dca7a6b70000000000000003", ["18f635", "08dca7a6b7", "0000000000000003"]],
    ["a5b0c1f2-3d4e-4f60-8a7b-9c0d1e2f3a4b", ["a5b0c1f2-3d4e-4f60-8a7b-", "9c0d1e2f3a4b", ""]],
    ["20261231_021458_00012_x7k2m", ["20261231_021458", "_00012_x7k2m", ""]],
  ])("cuts %s to what tells it from the others", (id, parts) => {
    expect(drawnOf(id)).toEqual(parts);
  });
});
