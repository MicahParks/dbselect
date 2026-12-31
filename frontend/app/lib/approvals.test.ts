import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { ApprovalSchema, ApprovalState } from "~/gen/dbselect/v1/approval_service_pb";
import {
  decidedOf,
  firstLines,
  leftText,
  outcomeOf,
  outcomeWords,
  secondsLeft,
  waitingOf,
} from "./approvals";
import { revealed } from "./text";

const request = (id: string, state: ApprovalState) =>
  create(ApprovalSchema, { id, state, client: "robot", connection: "prod" });

describe("approvals", () => {
  it("lists what waits oldest first, and the rest newest first", () => {
    const all = [
      request("4", ApprovalState.WAITING),
      request("3", ApprovalState.RUNNING),
      request("2", ApprovalState.WAITING),
      request("1", ApprovalState.EXPIRED),
    ];
    expect(waitingOf(all).map((a) => a.id)).toEqual(["2", "4"]);
    expect(decidedOf(all).map((a) => a.id)).toEqual(["3", "1"]);
  });

  it("counts down to the expiry and no further", () => {
    const approval = create(ApprovalSchema, { expireTime: timestampFromMs(100_000) });
    expect(leftText(secondsLeft(approval, 28_500))).toBe("1:12");
    expect(leftText(secondsLeft(approval, 100_000))).toBe("0:00");
    expect(leftText(secondsLeft(approval, 200_000))).toBe("0:00");
  });

  it("says that nothing ran for every end but an approval's", () => {
    const states = Object.values(ApprovalState).filter((s) => typeof s === "number");
    for (const state of states) {
      const words = outcomeWords(request("1", state));
      const approved = [ApprovalState.DONE, ApprovalState.FAILED].includes(state);
      const over = ![
        ApprovalState.UNSPECIFIED,
        ApprovalState.WAITING,
        ApprovalState.RUNNING,
      ].includes(state);
      expect(words.includes("Nothing ran")).toBe(over && !approved);
      expect(outcomeOf(state).word).not.toBe("");
    }
  });

  it("takes the first lines that hold anything", () => {
    expect(firstLines("\n\n  \nUPDATE t\n\nSET a = 1\nWHERE b", 2)).toBe("UPDATE t\nSET a = 1");
  });
});

describe("revealed", () => {
  it.each([
    ["SELECT 'é' -- 你好 👩‍💻", ["U+200D"]],
    ["a\tb\r\nc\n", []],
    ["a\rb", ["U+000D"]],
    ["/*\u202e */ DROP\u2066", ["U+202E", "U+2066"]],
    ["pass\u200bword\u0000\u3164", ["U+200B", "U+0000", "U+3164"]],
  ])("writes out what %j does not show", (text, want) => {
    const runs = revealed(text);
    expect(runs.filter((r) => r.unseen).map((r) => r.text)).toEqual(want);
    expect(
      runs
        .filter((r) => !r.unseen)
        .map((r) => r.text)
        .join(""),
    ).toBe(text.replace(/\r(?!\n)|[\u202e\u2066\u200b\u0000\u3164\u200d]/g, ""));
  });
});
