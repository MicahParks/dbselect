import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  PipelinePreviewSchema,
  PipelineRefusal,
  PipelineSample,
  PipelineSchema,
} from "~/gen/dbselect/v1/pipeline_pb";
import {
  adopted,
  blockedBy,
  carried,
  collectionCall,
  drawsAgain,
  headNote,
  liveOf,
  previewKey,
  saidOf,
  statesOf,
  throughStage,
  typed,
  without,
  type Answer,
  type Live,
} from "./model";

/** read is a text as the server reads it, its stages the parts between | marks and those off written off(…). */
function read(marked: string, before?: Live): Live {
  const text = marked.replaceAll("|", "");
  const stages = [];
  let from = -1;
  let at = 0;
  for (const ch of marked) {
    if (ch !== "|") {
      at += 1;
      continue;
    }
    if (from < 0) {
      from = at;
      continue;
    }
    const own = [...text].slice(from, at).join("");
    const operator = /\$\w+/.exec(own)?.[0] ?? "";
    const open = [...own].indexOf("{");
    const length = [...own].lastIndexOf("}") + 1 - open;
    stages.push({
      offset: from,
      length: at - from,
      bracesOffset: from + open,
      bracesLength: length,
      operator,
      off: own.trimStart().startsWith("// {"),
      writes: operator === "$out",
      writesInto: operator === "$out" ? "archive" : "",
    });
    from = -1;
  }
  const points = [...text];
  const open = points.indexOf("[") + 1;
  const shut = points.lastIndexOf("]");
  const live = before ?? liveOf(text);
  return adopted(
    live,
    create(PipelineSchema, {
      length: points.length,
      collection: "orders",
      stagesOffset: open,
      stagesLength: shut - open,
      stages,
    }),
    text,
  );
}

const texts = (live: Live) => live.cards.map((c) => live.text.slice(c.from, c.to));
const ids = (live: Live) => live.cards.map((c) => c.id);
const three =
  'db.orders.aggregate([|{$match: {a: "😀"}}|, |{$sort: {a: 1}}|, |{$limit: 5}|]).toArray()';

describe("a card's own text", () => {
  it("is changed in the query's, and in nothing beside it", () => {
    const live = read(three);
    const done = typed(live, live.cards[1]!.id, "{$sort: {a: -1, b: 1}}", false)!;
    expect(done.live.text).toBe(
      'db.orders.aggregate([{$match: {a: "😀"}}, {$sort: {a: -1, b: 1}}, {$limit: 5}]).toArray()',
    );
    expect(texts(done.live)).toEqual([
      '{$match: {a: "😀"}}',
      "{$sort: {a: -1, b: 1}}",
      "{$limit: 5}",
    ]);
    const { from, to, insert } = done.change;
    expect(live.text.slice(0, from) + insert + live.text.slice(to)).toBe(done.live.text);
    expect(typed(live, live.cards[1]!.id, "{$sort: {a: 1}}", false)).toBeUndefined();
  });

  it("keeps what is typed at its end, whatever follows it", () => {
    const live = read("db.a.aggregate([|{$limit: 5}|,|{$skip: 1}|])");
    const done = typed(live, live.cards[0]!.id, "{$limit: 5},", false)!;
    expect(texts(done.live)).toEqual(["{$limit: 5},", "{$skip: 1}"]);
  });

  it("does not take the comma after it into a comment", () => {
    const live = read(three);
    const id = live.cards[0]!.id;
    const once = typed(live, id, '{$match: {a: "😀"}} // a', true)!;
    expect(once.live.text).toContain('{$match: {a: "😀"}} // a\n, {$sort');
    expect(texts(once.live)[0]).toBe('{$match: {a: "😀"}} // a');
    const twice = typed(once.live, id, '{$match: {a: "😀"}} // ab', true)!;
    expect(twice.live.text).toContain("// ab\n, {$sort");
    expect(texts(twice.live)[1]).toBe("{$sort: {a: 1}}");
  });
});

describe("a card", () => {
  it("stays itself when it is moved, turned off, and has others beside it", () => {
    const live = read(three);
    const [a, b, c] = ids(live);
    const moved = read(
      'db.orders.aggregate([|{$sort: {a: 1}}|, |{$limit: 5}|, |{$match: {a: "😀"}}|]).toArray()',
      live,
    );
    expect(ids(moved)).toEqual([b, c, a]);
    const off = read(
      'db.orders.aggregate([|{$match: {a: "😀"}}|,\n  |// {$sort: {a: 1}},|\n  |{$limit: 5}|]).toArray()',
      live,
    );
    expect(ids(off)).toEqual([a, b, c]);
    const added = read(
      'db.orders.aggregate([|{$match: {a: "😀"}}|, |{$skip: 1}|, |{$sort: {a: 1}}|, |{$limit: 5}|]).toArray()',
      live,
    );
    expect([ids(added)[0], ids(added)[2], ids(added)[3]]).toEqual([a, b, c]);
    expect(ids(live)).not.toContain(ids(added)[1]);
    const removed = read("db.orders.aggregate([|{$sort: {a: 1}}|, |{$limit: 5}|]).toArray()", live);
    expect(ids(removed)).toEqual([b, c]);
  });

  it("keeps its place while the text changes elsewhere, as an undo does", () => {
    const live = read(three);
    const undone = carried(live, live.text.replace("{$match", "/* new */ {$match"));
    expect(texts(undone).slice(1)).toEqual(["{$sort: {a: 1}}", "{$limit: 5}"]);
  });

  it("is marked, and the rest kept, when its text cannot be read", () => {
    const live = read(three);
    const id = live.cards[1]!.id;
    const broken = adopted(
      typed(live, id, "{$sort: {a: 1}", false)!.live,
      create(PipelineSchema, {
        refusal: PipelineRefusal.UNREADABLE,
        fault: { message: "expected a key", offset: 40 },
      }),
    );
    expect(blockedBy(broken)).toEqual({ index: 1, message: "expected a key" });
    expect(texts(broken)).toEqual(['{$match: {a: "😀"}}', "{$sort: {a: 1}", "{$limit: 5}"]);
    expect(without(broken, id)).toBe(
      'db.orders.aggregate([{$match: {a: "😀"}},  {$limit: 5}]).toArray()',
    );
    // On the way in there is no card to mark.
    const fresh = adopted(
      liveOf("db.a.aggregate([{])"),
      create(PipelineSchema, {
        refusal: PipelineRefusal.UNREADABLE,
        fault: { message: "expected a key", offset: 17 },
      }),
    );
    expect(fresh.refused).toEqual({
      kind: PipelineRefusal.UNREADABLE,
      message: "expected a key",
      at: 17,
    });
  });
});

describe("a statement cut after a stage", () => {
  it("keeps what stands before the pipeline and after it", () => {
    const live = read(three);
    expect(throughStage(live, 1)).toEqual({
      text: 'db.orders.aggregate([{$match: {a: "😀"}}, {$sort: {a: 1}}]).toArray()',
      offset: 0,
    });
  });
});

describe("previews", () => {
  const unknown: Answer = { reading: false, stopped: false, asked: false };
  const done: Answer = { ...unknown, preview: create(PipelinePreviewSchema, {}) };

  it("depend on the stages to them alone, and not on their comments", () => {
    const live = read(three);
    const later = read(
      'db.orders.aggregate([|/* c */ {$match: {a: "😀"}}|, |{$sort: {a: 1}}|, |{$limit: 6}|]).toArray()',
    );
    expect(previewKey(later, 1)).toBe(previewKey(live, 1));
    expect(previewKey(later, 2)).not.toBe(previewKey(live, 2));
  });

  it("go one at a time, in order", () => {
    const live = read(three);
    expect(statesOf(live, [unknown, unknown, unknown], true)).toEqual({
      states: [
        { is: "reading" },
        { is: "waits", on: 0, why: "reading" },
        { is: "waits", on: 0, why: "reading" },
      ],
      next: 0,
    });
    expect(statesOf(live, [done, { ...unknown, reading: true }, unknown], true).next).toBe(-1);
    expect(statesOf(live, [done, unknown, unknown], true).next).toBe(1);
    expect(statesOf(live, [unknown, unknown, unknown], false).next).toBe(-1);
    expect(statesOf(live, [unknown, { ...unknown, asked: true }, unknown], false).next).toBe(1);
  });

  it("stop at a stage that writes, one that is refused, and one that is stopped", () => {
    const writes = read("db.a.aggregate([|{$match: {}}|, |{$out: 'b'}|, |{$limit: 1}|])");
    expect(statesOf(writes, [done, unknown, unknown], true)).toEqual({
      states: [
        { is: "done", preview: done.preview },
        { is: "writes" },
        { is: "waits", on: 1, why: "writes" },
      ],
      next: -1,
    });
    const live = read(three);
    const refused = {
      ...unknown,
      preview: create(PipelinePreviewSchema, { error: { message: "no" }, stage: 0 }),
    };
    expect(statesOf(live, [refused, unknown, unknown], true).states[2]).toEqual({
      is: "waits",
      on: 0,
      why: "refused",
    });
    expect(statesOf(live, [{ ...unknown, stopped: true }, unknown, unknown], true)).toMatchObject({
      states: [{ is: "stopped" }, { why: "stopped" }, { why: "stopped" }],
      next: -1,
    });
  });

  it("draw another sample once for the stages that share it", () => {
    const live = read(
      "db.a.aggregate([|{$match: {}}|, |{$match: {b: 1}}|, |{$sort: {a: 1}}|, |{$limit: 1}|])",
    );
    expect(live.cards.map((_, i) => drawsAgain(live.cards, i))).toEqual([true, true, false, false]);
    const group = read("db.a.aggregate([|{$group: {_id: 1}}|, |{$limit: 1}|])");
    expect(group.cards.map((_, i) => drawsAgain(group.cards, i))).toEqual([true, false]);
  });
});

describe("what a preview says of its documents", () => {
  const some = { documents: Array<string>(10).fill("{}"), more: true };
  const first = { sample: PipelineSample.FIRST, sampleSize: 1000 };
  const cases: Record<
    string,
    {
      preview: MessageInitShape<typeof PipelinePreviewSchema>;
      operator?: string;
      reads?: string[];
      counted?: bigint;
      chip: string;
      line: string;
      notes?: string[];
    }
  > = {
    "a sample": {
      preview: { ...some, ...first, out: 212n, read: 1000 },
      chip: "sample",
      line: "10 of 212 out, from the first 1,000 documents of orders.",
    },
    "a sample after a $match, with a group's total": {
      preview: { ...some, ...first, out: 212n, read: 1000, cut: 1 },
      operator: "$group",
      chip: "sample",
      line: "10 of 212 out, from the first 1,000 documents of orders that pass stage 1.",
      notes: ["Worked out from the 1,000 read, not from all of orders."],
    },
    "a random sample that gave more than is counted": {
      preview: {
        ...some,
        sample: PipelineSample.RANDOM,
        sampleSize: 1000,
        out: 100_000n,
        outCapped: true,
        read: 1000,
        cut: 2,
      },
      operator: "$lookup",
      reads: ["customers"],
      chip: "sample",
      line: "10 of more than 100,000 out, from a random 1,000 documents of orders that pass stages 1 to 2. Another read picks others.",
      notes: ["customers is read whole; only orders is a sample."],
    },
    "a sample that gave nothing": {
      preview: { ...first, out: 0n, read: 1000 },
      chip: "sample",
      line: "None of the first 1,000 documents of orders came out. All of orders may give some.",
    },
    "every document there is": {
      preview: { ...some, ...first, out: 212n, read: 640, readAll: true },
      operator: "$group",
      chip: "whole collection",
      line: "orders holds 640 documents, all read. 10 of 212 out.",
    },
    "every document that passes": {
      preview: { ...some, ...first, out: 12n, read: 12, readAll: true, cut: 1 },
      chip: "whole collection",
      line: "12 documents of orders pass stage 1, all read. 10 of 12 out.",
    },
    "the whole, not counted": {
      preview: { ...some, sample: PipelineSample.WHOLE },
      chip: "whole collection",
      line: "The first 10 out.",
    },
    "the whole, counted": {
      preview: { ...some, sample: PipelineSample.WHOLE },
      counted: 31_204n,
      chip: "whole collection",
      line: "10 of 31,204 out.",
    },
  };
  for (const [name, c] of Object.entries(cases)) {
    it(name, () => {
      const said = saidOf(
        create(PipelinePreviewSchema, c.preview),
        { operator: c.operator ?? "$match", reads: c.reads ?? [] },
        "orders",
        c.counted,
      );
      expect([said.chip, said.line, said.notes]).toEqual([c.chip, c.line, c.notes ?? []]);
      expect(said.sample).toBe(c.chip === "sample");
    });
  }

  it("is said over the stages too", () => {
    const live = read(three);
    expect(headNote(live, "first", 1000, 10)).toBe(
      "Previews read the first 1,000 documents of orders that pass stage 1. Run reads all of it.",
    );
    expect(headNote(live, "whole", 1000, 10)).toBe(
      "Previews read all of orders, for at most 10 seconds a stage.",
    );
  });
});

describe("collectionCall", () => {
  it("quotes a name that is no plain word", () => {
    expect(["orders", "fs.files", "a b", "9x"].map(collectionCall)).toEqual([
      "db.orders",
      "db.fs.files",
      'db.getCollection("a b")',
      'db.getCollection("9x")',
    ]);
  });
});
