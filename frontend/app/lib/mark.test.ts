import { describe, expect, it } from "vitest";

import { SWATCHES, colorText, contrast, inkOn, luminance, markOf, validColor } from "./mark";

describe("luminance and contrast", () => {
  it("are WCAG's: black against white is 21 to 1", () => {
    expect(luminance("#000000")).toBe(0);
    expect(luminance("#ffffff")).toBeCloseTo(1, 10);
    expect(contrast(luminance("#000000"), luminance("#ffffff"))).toBeCloseTo(21, 10);
  });

  it("match the published ratio of a known pair", () => {
    // #767676 is the lightest gray that passes AA on white: 4.54 to 1.
    expect(contrast(luminance("#767676"), 1)).toBeCloseTo(4.54, 2);
    expect(contrast(luminance("#FF0000"), 1)).toBeCloseTo(4.0, 1);
  });
});

describe("inkOn", () => {
  it.each([
    ["#000000", "light"],
    ["#ffffff", "dark"],
    ["#dc2626", "light"],
    ["#eab308", "dark"],
    ["#16a34a", "dark"],
    ["#2563eb", "light"],
    ["#9333ea", "light"],
    ["#00ffff", "dark"],
    ["#1e293b", "light"],
  ] as const)("reads %s under %s ink", (color, ink) => {
    expect(inkOn(color)).toBe(ink);
  });

  it("passes AA on every color: no fill is too close to both inks", () => {
    let worst = 21;
    const hex = (n: number) => n.toString(16).padStart(2, "0");
    for (let r = 0; r < 256; r += 5) {
      for (let g = 0; g < 256; g += 5) {
        for (let b = 0; b < 256; b += 5) {
          const color = `#${hex(r)}${hex(g)}${hex(b)}`;
          const l = luminance(color);
          worst = Math.min(worst, contrast(l, inkOn(color) === "dark" ? 0 : 1));
        }
      }
    }
    expect(worst).toBeGreaterThanOrEqual(4.5);
  });

  it("reads every suggestion at AA", () => {
    for (const { color } of SWATCHES) {
      expect(contrast(luminance(color), inkOn(color) === "dark" ? 0 : 1)).toBeGreaterThanOrEqual(
        4.5,
      );
    }
  });
});

describe("a color", () => {
  it("is six hex digits after a hash, in either case", () => {
    expect(validColor("#d92d20")).toBe(true);
    expect(validColor("#D92D20")).toBe(true);
    for (const not of ["", "d92d20", "#d92", "#d92d20ff", "red", "#d92d2g", " #d92d20"]) {
      expect(validColor(not)).toBe(false);
    }
  });

  it("is named by its suggestion, else as written", () => {
    expect(colorText("#DC2626")).toBe("Red");
    expect(colorText("#0F766E")).toBe("#0f766e");
  });

  it("paints with its ink, and not at all when it is none or not one", () => {
    expect(markOf("#dc2626")).toEqual({
      "data-mark-ink": "light",
      style: { "--db-mark": "#dc2626" },
    });
    expect(markOf("")).toBeUndefined();
    expect(markOf("url(x)")).toBeUndefined();
  });
});
