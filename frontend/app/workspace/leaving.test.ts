import { describe, expect, it } from "vitest";

import { leavingLabel, type Leaving } from "./leaving";

const nothing: Leaving = {
  unsaved: false,
  transactions: 0,
  debugging: 0,
  filling: false,
  syncing: false,
  converting: false,
};

describe("leavingLabel", () => {
  it.each<[Partial<Leaving>, string]>([
    [{ unsaved: true, converting: true }, "Discard and disconnect"],
    [{ transactions: 1, syncing: true }, "Roll back and disconnect"],
    [{ debugging: 1 }, "Stop and disconnect"],
    [{ filling: true }, "Stop the fill and disconnect"],
    [{ syncing: true }, "Stop the sync and disconnect"],
    [{ converting: true }, "Stop the conversion and disconnect"],
    [{ syncing: true, converting: true }, "Stop them and disconnect"],
  ])("names what %o ends", (ends, want) => {
    expect(leavingLabel({ ...nothing, ...ends })).toBe(want);
  });
});
