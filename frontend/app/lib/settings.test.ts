import { describe, expect, it } from "vitest";

import { pageSizes } from "./settings";

describe("pageSizes", () => {
  it.each([
    [25, 1000, [25, 50, 100, 250, 500, 1000]],
    [10, 1000, [10, 25, 50, 100, 250, 500, 1000]],
    [40, 100, [25, 40, 50, 100]],
    [5, 5, [5]],
    [2000, 5000, [25, 50, 100, 250, 500, 1000, 2000]],
  ])("offers the server's default of %i under its limit of %i", (defaultSize, maxSize, want) => {
    expect(pageSizes(defaultSize, maxSize)).toEqual(want);
  });
});
