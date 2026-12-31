import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { CommitUndoSchema } from "~/gen/dbselect/v1/dbselect_service_pb";
import { CommittedStore, committedLabel, timeOf } from "./committed";

const commit = { at: new Date(2026, 0, 2, 14, 2), count: 1, parts: "1 row edited", rows: "" };
const none: ReadonlySet<string> = new Set();

describe("CommittedStore", () => {
  it("lists a table's commits newest first and shows the last until it is dismissed", () => {
    const store = new CommittedStore();
    store.add("a", create(CommitUndoSchema, { undoId: "1" }), commit, none);
    store.add("a", create(CommitUndoSchema, { undoId: "2" }), commit, none);
    store.add("b", create(CommitUndoSchema, { undoId: "3" }), commit, none);
    expect(store.undoable("a").map((c) => c.undoId)).toEqual(["2", "1"]);
    expect(store.last("a")?.undoId).toBe("2");
    store.dismiss("a");
    expect(store.last("a")).toBeUndefined();
    expect(store.undoable("a")).toHaveLength(2);
  });

  it("shows a commit that cannot be undone, and offers no undo of it", () => {
    const store = new CommittedStore();
    store.add("a", create(CommitUndoSchema, { why: "too large" }), commit, none);
    expect(store.last("a")?.why).toBe("too large");
    expect(store.undoable("a")).toEqual([]);
  });

  it("forgets the commits the server let go of, in every table, and counts those not put back", () => {
    const store = new CommittedStore();
    store.add("a", create(CommitUndoSchema, { undoId: "1" }), commit, none);
    store.add("b", create(CommitUndoSchema, { undoId: "2" }), commit, none);
    const undo = create(CommitUndoSchema, { undoId: "3", dropped: ["1", "2"] });
    store.add("b", undo, commit, new Set(["2"]));
    expect(store.undoable("a")).toEqual([]);
    expect(store.last("a")).toBeUndefined();
    expect(store.undoable("b").map((c) => c.undoId)).toEqual(["3"]);
    expect(store.last("b")?.dropped).toBe(1);
  });
});

it("says how many changes were committed, and when", () => {
  expect(committedLabel(1)).toBe("Committed 1 change");
  expect(committedLabel(1200)).toBe("Committed 1,200 changes");
  const today = timeOf(commit.at, commit.at);
  expect(timeOf(commit.at, new Date(2026, 0, 3))).toContain(today);
  expect(timeOf(commit.at, new Date(2026, 0, 3))).not.toBe(today);
});
