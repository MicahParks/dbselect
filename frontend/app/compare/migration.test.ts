import { describe, expect, it } from "vitest";

import { downOf } from "./migration";

describe("the down's name", () => {
  const names: Record<string, string> = {
    "": "",
    "/tmp/": "",
    "/tmp/shop.up.sql": "/tmp/shop.down.sql",
    "/up/shop.sql": "/up/shop.down.sql",
    "C:\\up\\0007_up.sql": "C:\\up\\0007_down.sql",
    "/a/UP.sql": "/a/DOWN.sql",
    "/a/setup.sql": "/a/setup.down.sql",
    "/a/follow-up.up.sql": "/a/follow-up.down.sql",
    "/a/plan": "/a/plan.down",
  };
  for (const [up, down] of Object.entries(names)) {
    it(`of ${up || "nothing"} is ${down || "nothing"}`, () => expect(downOf(up)).toBe(down));
  }
});
