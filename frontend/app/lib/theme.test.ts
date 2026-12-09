import { describe, expect, it } from "vitest";

import { themeClasses } from "./theme";

describe("themeClasses", () => {
  it("is Brutalist on the default palette unless the URL names others", () => {
    const cases: Record<string, [string | undefined, string[]]> = {
      "no parameters": [undefined, ["wa-theme-brutalist", "wa-palette-default"]],
      "an unrelated parameter": ["scheme=dark", ["wa-theme-brutalist", "wa-palette-default"]],
      "every parameter": [
        "theme=glossy&palette=elegant&brand=indigo",
        ["wa-theme-glossy", "wa-palette-elegant", "wa-brand-indigo"],
      ],
      "an empty brand": ["brand=", ["wa-theme-brutalist", "wa-palette-default"]],
    };
    for (const [name, [query, want]] of Object.entries(cases)) {
      const params = query === undefined ? undefined : new URLSearchParams(query);
      expect(themeClasses(params), name).toEqual(want);
    }
  });
});
