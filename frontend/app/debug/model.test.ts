import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import {
  DebugBreakpointSchema,
  DebugBreakpointState,
  DebugComparison,
  DebugEndedSchema,
  DebugEndReason,
  DebugFrameSchema,
  DebugPauseReason,
  DebugRunningSchema,
  DebugVariableSchema,
} from "~/gen/dbselect/v1/debug_pb";
import {
  answered,
  type Condition,
  conditionSays,
  fresh,
  frameKey,
  leavesSays,
  limitChoices,
  minutesText,
  outcomeOf,
  passedSays,
  passOf,
  passSays,
  type Point,
  pointSays,
  relined,
  requested,
  routineUnit,
  sentence,
  stopSays,
  timeLeft,
  toggled,
  told,
  Values,
  whenSays,
} from "./model";

const unit = routineUnit("app", "pay(integer)", false, "app.pay(integer)");
const other = routineUnit("app", "tax(numeric)", false, "app.tax(numeric)");
const lines = [3, 4, 6, 9];
const at = (points: Point[]) => points.map((p) => `${p.unit.id}:${p.line}`);

const variable = (path: string, text: string | null) =>
  create(DebugVariableSchema, {
    path,
    name: path,
    value: text === null ? { isNull: true } : { text },
  });

const frame = (index: number, id: string, line: number) =>
  create(DebugFrameSchema, {
    index,
    line,
    name: id,
    unit: { kind: unit.kind, schema: "app", id },
  });

describe("toggled", () => {
  it("sets a breakpoint on a line that takes one, and removes it again", () => {
    const set = toggled([], unit, 4, lines, "a");
    expect(at(set.points)).toEqual(["pay(integer):4"]);
    expect(set.said).toBe("Breakpoint set on line 4");
    const removed = toggled(set.points, unit, 4, lines, "b");
    expect(removed.points).toEqual([]);
    expect(removed.said).toBe("Breakpoint removed from line 4");
  });

  it("moves to the next line that takes one, and says so", () => {
    const set = toggled([], unit, 5, lines, "a");
    expect(at(set.points)).toEqual(["pay(integer):6"]);
    expect(set.said).toBe("Breakpoint set on line 6, the next that takes one");
    expect(set.points.map(pointSays)).toEqual(["Moved from line 5: that line takes none."]);
  });

  it("sets none past the last line that takes one, nor a second on one line", () => {
    expect(toggled([], unit, 10, lines, "a")).toEqual({
      points: [],
      said: "No line from 10 on takes a breakpoint",
    });
    const one = toggled([], unit, 6, lines, "a").points;
    const again = toggled(one, unit, 5, lines, "b");
    expect(again.points).toBe(one);
    expect(again.said).toBe("Line 5 takes no breakpoint, and line 6 has one");
  });

  it("takes any line while the lines that take one are not known", () => {
    expect(at(toggled([], unit, 5, undefined, "a").points)).toEqual(["pay(integer):5"]);
  });

  it("keeps each unit's apart, in the order of their names and lines", () => {
    let points = toggled([], other, 2, undefined, "a").points;
    points = toggled(points, unit, 9, lines, "b").points;
    points = toggled(points, unit, 3, lines, "c").points;
    expect(at(points)).toEqual(["pay(integer):3", "pay(integer):9", "tax(numeric):2"]);
  });
});

describe("relined", () => {
  const points: Point[] = [
    { id: "a", unit, line: 3, disabled: false },
    { id: "b", unit, line: 4, disabled: true, said: { state: "refused", why: "no" } },
    { id: "c", unit: other, line: 4, disabled: false },
  ];

  it("follows an edit, and forgets what was said of a line that moved", () => {
    const next = relined(
      points,
      "1\napp\npay(integer)\n1",
      new Map([
        ["a", 3],
        ["b", 7],
      ]),
    );
    expect(next.map((p) => [p.id, p.line, p.said?.state])).toEqual([
      ["a", 3, undefined],
      ["b", 7, undefined],
      ["c", 4, undefined],
    ]);
  });

  it("makes one of two that an edit brought to the same line", () => {
    const next = relined(
      points,
      "1\napp\npay(integer)\n1",
      new Map([
        ["a", 4],
        ["b", 4],
      ]),
    );
    expect(next.map((p) => p.id)).toEqual(["a", "c"]);
  });
});

describe("answered", () => {
  const points: Point[] = [
    { id: "a", unit, line: 3, disabled: false },
    { id: "b", unit, line: 5, disabled: false },
    { id: "c", unit, line: 8, disabled: false },
    { id: "d", unit, line: 9, disabled: false, said: { state: "pending", why: "" } },
  ];
  const answer = (id: string, state: DebugBreakpointState, line: number, why = "") =>
    create(DebugBreakpointSchema, { id, state, line, why });

  it("takes what the debugger says became of each", () => {
    const next = answered(points, [
      answer("a", DebugBreakpointState.SET, 3),
      answer("b", DebugBreakpointState.MOVED, 6, "line 5 is a comment"),
      answer("c", DebugBreakpointState.REFUSED, 8, "the unit is not compiled for debugging"),
      answer("d", DebugBreakpointState.SET, 9),
    ]);
    expect(next.map((p) => [p.id, p.line, pointSays(p)])).toEqual([
      ["a", 3, ""],
      ["b", 6, "Moved from line 5: line 5 is a comment."],
      ["c", 8, "Not set: the unit is not compiled for debugging."],
      ["d", 9, ""],
    ]);
  });

  it("keeps saying where a moved one came from once it is set there", () => {
    const moved = answered(points, [answer("b", DebugBreakpointState.MOVED, 6)]);
    const again = answered(moved, [answer("b", DebugBreakpointState.SET, 6)]);
    expect(pointSays(again.find((p) => p.id === "b")!)).toBe(
      "Moved from line 5: that line takes none.",
    );
  });

  it("asks for each as it is kept", () => {
    expect(requested(points.slice(0, 1))).toEqual([
      {
        id: "a",
        unit: { kind: 1, schema: "app", id: "pay(integer)", part: 1 },
        line: 3,
        disabled: false,
        condition: undefined,
        pass: 0,
      },
    ]);
  });
});

describe("a pass", () => {
  const total: Condition = { path: "total", comparison: DebugComparison.GREATER, value: "100" };

  it("is read as it is typed: none and the first stop each time, and what is no pass is refused", () => {
    expect([passOf(""), passOf(" 1 "), passOf("2"), passOf("4294967295")]).toEqual([
      undefined,
      undefined,
      2,
      4294967295,
    ]);
    for (const wrong of ["0", "-3", "2.5", "1e3", "third", "4294967296"]) {
      expect(passOf(wrong)).toBeNaN();
    }
  });

  it("is said with the condition it counts", () => {
    expect(whenSays({})).toBe("");
    expect(whenSays({ pass: 1500 })).toBe("from pass 1,500");
    expect(whenSays({ condition: total })).toBe("only when total > 100");
    expect(whenSays({ condition: total, pass: 3 })).toBe("only when total > 100, from pass 3");
  });

  it("goes with its breakpoint, as zero where it stops at the first", () => {
    const sent = requested([
      { id: "a", unit, line: 4, disabled: false, pass: 5 },
      { id: "b", unit, line: 6, disabled: false },
    ]);
    expect(sent.map((p) => p.pass)).toEqual([5, 0]);
  });

  it("is counted beside its breakpoint while a run is on", () => {
    expect(passSays(0, undefined)).toBe("");
    expect(passSays(3, undefined)).toBe("pass 3");
    expect(passSays(0, 5)).toBe("pass 0 of 5");
    expect(passSays(4, 5)).toBe("pass 4 of 5");
    expect(passSays(5, 5)).toBe("pass 5");
    expect(passSays(1200, 5)).toBe("pass 1,200");
  });

  it("is told by a running run, and stays as told while it stands", () => {
    let session = told(fresh, {
      case: "running",
      value: create(DebugRunningSchema, { passes: [{ breakpointId: "a", passes: 2 }] }),
    });
    expect(session.passes).toEqual({ a: 2 });
    session = told(session, {
      case: "paused",
      value: { frames: [], breakpointIds: ["a"], unjudged: [], refused: "" } as never,
    });
    expect(session.passes).toEqual({ a: 2 });
    session = told(session, { case: "running", value: create(DebugRunningSchema, {}) });
    expect(session.passes).toEqual({});
  });
});

describe("a condition", () => {
  const point = (condition: Condition): Point => ({
    id: "a",
    unit,
    line: 4,
    disabled: false,
    condition,
  });

  it("reads as it is written", () => {
    const says = (comparison: DebugComparison, value: string) =>
      conditionSays({ path: "total", comparison, value });
    expect(says(DebugComparison.GREATER_OR_EQUAL, "100")).toBe("total >= 100");
    expect(says(DebugComparison.NOT_EQUAL, "")).toBe("total <> ''");
    expect(says(DebugComparison.IS_NOT_NULL, "left over")).toBe("total is not null");
  });

  it("goes with its breakpoint, a test for NULL without a value", () => {
    const sent = requested([
      point({ path: "total", comparison: DebugComparison.LESS, value: "10" }),
      point({ path: "note", comparison: DebugComparison.IS_NULL, value: "left over" }),
      { id: "b", unit, line: 6, disabled: false },
    ]);
    expect(sent.map((p) => p.condition)).toEqual([
      { path: "total", comparison: DebugComparison.LESS, value: "10" },
      { path: "note", comparison: DebugComparison.IS_NULL, value: "" },
      undefined,
    ]);
  });

  it("stays with a breakpoint the debugger moved", () => {
    const moved = answered(
      [point({ path: "total", comparison: DebugComparison.EQUAL, value: "1" })],
      [create(DebugBreakpointSchema, { id: "a", line: 6, state: DebugBreakpointState.MOVED })],
    );
    expect(moved.map((p) => [p.line, p.condition?.path])).toEqual([[6, "total"]]);
  });
});

describe("told", () => {
  const frames = [frame(0, "tax(numeric)", 2), frame(1, "pay(integer)", 4)];
  const endTime = timestampFromMs(90_000);

  it("follows a run from its start to its end", () => {
    let session = told(fresh, { case: "started", value: {} as never });
    expect(session.phase).toBe("running");
    session = told(session, {
      case: "paused",
      value: {
        reason: DebugPauseReason.BREAKPOINT,
        frames,
        breakpointIds: ["a"],
        unjudged: [],
        refused: "",
        endTime,
      } as never,
    });
    expect(session).toMatchObject({ phase: "paused", stops: 1, hit: ["a"], endTime: 90_000 });
    expect(stopSays(session)).toBe("Paused on line 2 of tax(numeric) at a breakpoint");
    session = told(session, {
      case: "running",
      value: create(DebugRunningSchema, { waiting: "session 41" }),
    });
    expect(session).toMatchObject({ phase: "running", waiting: "session 41", endTime: undefined });
    session = told(session, {
      case: "returned",
      value: { wrote: true, notUndone: ["a sequence's numbers"], endTime } as never,
    });
    expect(session).toMatchObject({ phase: "returned", wrote: true, waiting: "" });
    session = told(session, {
      case: "ended",
      value: create(DebugEndedSchema, { reason: DebugEndReason.RETURNED, kept: true }),
    });
    expect(session.phase).toBe("ended");
    expect(session.notUndone).toEqual(["a sequence's numbers"]);
    expect(session.frames).toBe(frames);
  });

  it("counts the breakpoints gone by, and says of a stop that no condition asked for it", () => {
    let session = told(fresh, {
      case: "running",
      value: create(DebugRunningSchema, { passed: 1200 }),
    });
    expect(session.passed).toBe(1200);
    expect(passedSays(session.passed)).toBe(
      "Came by a breakpoint 1,200 times, which did not stop it.",
    );
    expect(passedSays(1)).toBe("Came by a breakpoint once, which did not stop it.");
    expect(passedSays(0)).toBe("");
    session = told(session, {
      case: "paused",
      value: {
        reason: DebugPauseReason.BREAKPOINT,
        frames,
        breakpointIds: ["a"],
        unjudged: [{ breakpointId: "a", why: "There is no variable total here" }],
        refused: "",
      } as never,
    });
    expect(session).toMatchObject({ passed: 0, unjudged: [{ id: "a" }] });
    expect(stopSays(session)).toBe(
      "Paused on line 2 of tax(numeric) at a breakpoint. It stopped because the breakpoint's condition could not be judged. There is no variable total here.",
    );
    expect(
      told(session, { case: "running", value: create(DebugRunningSchema, {}) }).unjudged,
    ).toEqual([]);
  });

  it("counts a step that was refused as one more stop, and says why", () => {
    const paused = {
      reason: DebugPauseReason.STEP,
      frames,
      breakpointIds: [],
      unjudged: [],
      refused: "",
    };
    let session = told(fresh, { case: "paused", value: paused as never });
    session = told(session, {
      case: "paused",
      value: { ...paused, refused: "there is nothing to step out of" } as never,
    });
    expect(session).toMatchObject({ stops: 2, refused: "there is nothing to step out of" });
  });

  it("names a frame by its depth and its code, whatever is called above it", () => {
    expect(frameKey(frames, 1)).toBe(
      frameKey(
        [frames[1]!].map((f) => ({ ...f, index: 0 })),
        0,
      ),
    );
    expect(frameKey(frames, 0)).not.toBe(frameKey(frames, 1));
  });
});

describe("Values", () => {
  it("marks what changed since the stop before, with what it was", () => {
    const values = new Values();
    values.read("f", [variable("a", "1"), variable("b", null), variable("c", "x")]);
    expect(values.was("f", variable("a", "1"))).toBeUndefined();
    values.stopped();
    const now = [
      variable("a", "2"),
      variable("b", "set"),
      variable("c", "x"),
      variable("d", "new"),
    ];
    values.read("f", now);
    expect(now.map((v) => values.was("f", v))).toEqual([
      { text: "1" },
      { text: null },
      undefined,
      undefined,
    ]);
    expect(values.was("g", variable("a", "2"))).toBeUndefined();
  });

  it("keeps what a variable held before the customer set it", () => {
    const values = new Values();
    values.read("f", [variable("a", "1")]);
    values.set("f", variable("a", "1"), variable("a", "9"));
    expect(values.was("f", variable("a", "9"))).toEqual({ text: "1" });
    values.stopped();
    values.read("f", [variable("a", "9")]);
    expect(values.was("f", variable("a", "9"))).toBeUndefined();
  });

  it("says a set value replaced the one on screen, not the one of a stop ago", () => {
    const values = new Values();
    values.read("f", [variable("a", "150")]);
    values.stopped();
    values.read("f", [variable("a", "135")]);
    expect(values.was("f", variable("a", "135"))).toEqual({ text: "150" });
    values.set("f", variable("a", "135"), variable("a", "99"));
    expect(values.was("f", variable("a", "99"))).toEqual({ text: "135" });
  });
});

describe("words", () => {
  it("counts time down as a clock does", () => {
    expect(timeLeft(872_000, 0)).toBe("14:32");
    expect(timeLeft(45_000, 0)).toBe("0:45");
    expect(timeLeft(3_723_000, 0)).toBe("1:02:03");
    expect(timeLeft(0, 5000)).toBe("0:00");
  });

  it("writes a limit in words, and offers the server's own among round ones", () => {
    expect(minutesText(120_000)).toBe("2 minutes");
    expect(minutesText(3_600_000)).toBe("1 hour");
    expect(minutesText(30_000)).toBe("30 seconds");
    expect(limitChoices(900_000, 3_600_000).map(minutesText)).toEqual([
      "2 minutes",
      "5 minutes",
      "15 minutes",
      "30 minutes",
      "1 hour",
    ]);
    expect(limitChoices(120_000, 600_000).map(minutesText)).toEqual(["2 minutes", "5 minutes"]);
    expect(limitChoices(45_000, 60_000).map(minutesText)).toEqual(["45 seconds"]);
  });

  it("ends the server's sentences, once", () => {
    expect(sentence("It does not stop at an exception")).toBe("It does not stop at an exception.");
    expect(sentence("Done. ")).toBe("Done.");
    expect(sentence("")).toBe("");
  });

  it("says what a rollback leaves", () => {
    expect(leavesSays([])).toBe("");
    expect(leavesSays(["a sequence's numbers", "what an autonomous transaction committed"])).toBe(
      "A rollback does not take back a sequence's numbers and what an autonomous transaction committed.",
    );
  });

  it("says what became of what a run wrote", () => {
    const ended = (reason: DebugEndReason, kept = false) =>
      create(DebugEndedSchema, { reason, kept });
    const word = (reason: DebugEndReason, wrote: boolean, kept = false) =>
      outcomeOf(ended(reason, kept), wrote, 120_000).word;
    expect(word(DebugEndReason.RETURNED, true, true)).toBe("kept");
    expect(word(DebugEndReason.RETURNED, true)).toBe("rolled back");
    expect(word(DebugEndReason.RETURNED, false)).toBe("returned");
    expect(word(DebugEndReason.STOPPED, true)).toBe("stopped");
    expect(outcomeOf(ended(DebugEndReason.RETURNED), false, 120_000).says).not.toMatch(
      /changed nothing/,
    );
    const unknown = create(DebugEndedSchema, { reason: DebugEndReason.LOST, keptUnknown: true });
    expect(outcomeOf(unknown, true, 120_000).says).toMatch(/may be kept, or rolled back/);
    expect(outcomeOf(ended(DebugEndReason.TIMED_OUT), true, 120_000)).toMatchObject({
      word: "timed out",
      says: "It stood longer than 2 minutes, so it was stopped. What it wrote is rolled back.",
      tone: "warning",
    });
    // A routine that ends its own transactions has none of the run's: nothing of it is said to be rolled back.
    for (const reason of [
      DebugEndReason.RETURNED,
      DebugEndReason.FAILED,
      DebugEndReason.STOPPED,
      DebugEndReason.TIMED_OUT,
      DebugEndReason.LOST,
    ]) {
      const { says } = outcomeOf(ended(reason), false, 120_000, true);
      expect(says).toContain("What it committed as it ran stays.");
      expect(says).not.toMatch(/roll/);
    }
  });
});
