import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { Blocking, TableImpactSchema, TableWork } from "~/gen/dbselect/v1/change_impact_pb";
import { alarms, blockedFact, blocks, judged, lineOf, loudest, sizeOf } from "./impact";
import { AssessSchemaChangesResponseSchema } from "~/gen/dbselect/v1/dbselect_service_pb";

const { NONE, READS_AND_WRITES, UNSPECIFIED, WRITES } = Blocking;

function one(blocking: Blocking, work: TableWork, small = false) {
  const table = create(TableImpactSchema, {
    schema: "public",
    name: "orders",
    small,
    estimatedRows: 48_234_000,
    sizeBytes: 9_100_000_000n,
    changes: [{ change: "change column total's type", blocking, work }],
  });
  return judged(create(AssessSchemaChangesResponseSchema, { tables: [table] }))[0]!;
}

describe("levelOf", () => {
  it.each([
    ["a rewrite that blocks", READS_AND_WRITES, TableWork.REWRITE, false, "alarm"],
    ["the same on a small table", READS_AND_WRITES, TableWork.REWRITE, true, "quiet"],
    ["an index that blocks writes", WRITES, TableWork.INDEX, false, "alarm"],
    ["a rewrite that blocks nothing", NONE, TableWork.REWRITE, false, "quiet"],
    ["the catalog alone", READS_AND_WRITES, TableWork.NONE, false, "none"],
    ["no rule", UNSPECIFIED, TableWork.UNSPECIFIED, false, "unknown"],
    ["no rule on a small table", UNSPECIFIED, TableWork.UNSPECIFIED, true, "unknown"],
    ["half a rule", READS_AND_WRITES, TableWork.UNSPECIFIED, false, "unknown"],
  ])("of %s", (_, blocking, work, small, level) => {
    expect(one(blocking, work, small).level).toBe(level);
  });
});

describe("the words", () => {
  it("say what an alarm blocks, and while what", () => {
    const item = one(READS_AND_WRITES, TableWork.REWRITE);
    expect(lineOf(item)).toEqual({
      loud: "Blocks reads and writes",
      rest: " while it rewrites the table",
    });
    expect(blockedFact(item, false)).toBe("change column total's type: rewrites the table");
    expect(blockedFact(item, true)).toBe(
      "orders: change column total's type blocks reads and writes · 9.1 GB",
    );
  });

  it("say the worst of several", () => {
    const all = [one(WRITES, TableWork.INDEX), one(READS_AND_WRITES, TableWork.SCAN)];
    expect(blocks(all)).toBe("reads and writes");
    expect(blocks(all.slice(0, 1))).toBe("writes");
    expect(alarms([...all, one(NONE, TableWork.INDEX)])).toHaveLength(2);
  });
});

describe("loudest", () => {
  it("is a change's loudest step, wherever it stands", () => {
    const at = (changeIndex: number, blocking: Blocking, work: TableWork) => ({
      changeIndex,
      blocking,
      work,
    });
    const table = create(TableImpactSchema, {
      name: "orders",
      changes: [
        at(0, READS_AND_WRITES, TableWork.REWRITE),
        at(0, READS_AND_WRITES, TableWork.NONE),
        at(1, NONE, TableWork.INDEX),
        at(1, UNSPECIFIED, TableWork.UNSPECIFIED),
      ],
    });
    const of = loudest(judged(create(AssessSchemaChangesResponseSchema, { tables: [table] })));
    expect([...of].map(([index, j]) => [index, j.level])).toEqual([
      [0, "alarm"],
      [1, "unknown"],
    ]);
  });
});

describe("sizeOf", () => {
  it("is what the server keeps, and never a zero where it keeps none", () => {
    expect(sizeOf(create(TableImpactSchema, { estimatedRows: 48_234_000 }))).toBe(
      "about 48.2 million rows",
    );
    expect(sizeOf(create(TableImpactSchema, { estimatedRows: 12, sizeBytes: 16_384n }))).toBe(
      "about 12 rows, 16 kB",
    );
    expect(sizeOf(create(TableImpactSchema, { estimatedRows: 0, sizeBytes: 0n }))).toBe(
      "about 0 rows, 0 B",
    );
    expect(sizeOf(create(TableImpactSchema, { fileSizeBytes: 5_000_000n }))).toBe(
      "in a file of 5.0 MB",
    );
    expect(sizeOf(create(TableImpactSchema, {}))).toBe("size not known");
  });
});
