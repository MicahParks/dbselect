import { describe, expect, it } from "vitest";

import { fileNameOf } from "./download";

describe("fileNameOf", () => {
  const cases: Record<string, { title: string; want: string }> = {
    "a plain title": { title: "Revenue by month", want: "Revenue by month" },
    "a slash": { title: "Revenue/region", want: "Revenue-region" },
    "what Windows refuses, run together": { title: 'a<>:"\\|?*b', want: "a-b" },
    "a control character": { title: "a\tb\nc", want: "a-b-c" },
    "dots and spaces at the ends": { title: " .Revenue. ", want: "Revenue" },
    "dots inside": { title: "v1.2 results", want: "v1.2 results" },
    empty: { title: "", want: "chart" },
    "nothing left": { title: " .. ", want: "chart" },
  };
  for (const [name, { title, want }] of Object.entries(cases)) {
    it(name, () => {
      expect(fileNameOf(title, "chart")).toBe(want);
    });
  }
});
