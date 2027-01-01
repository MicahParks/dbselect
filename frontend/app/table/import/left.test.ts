import { beforeEach, describe, expect, it, vi } from "vitest";

import { causeOf, endImport, importedText, leftText, leftTitle, RowsLeft } from "./left";

const { cancelImport } = vi.hoisted(() => ({ cancelImport: vi.fn() }));
vi.mock("~/lib/api", () => ({ client: { cancelImport } }));

const open = { connectionId: "c", importId: "i" };
const end = (rowsCommitted: bigint, firstRowLeft: bigint, lastRowLeft: bigint) => ({
  rowsCommitted,
  firstRowLeft,
  lastRowLeft,
});

describe("endImport", () => {
  const cause = new Error("cancelled");
  beforeEach(() => {
    cancelImport.mockReset();
  });

  it("fails with the cause alone where nothing is left", async () => {
    cancelImport.mockResolvedValue(end(0n, 0n, 0n));
    expect(await endImport(open, cause, true)).toBe(cause);
  });

  const cases: Record<string, { ended: () => Promise<unknown>; title: string; text: RegExp }> = {
    "rows that may be there": {
      ended: () => Promise.resolve(end(0n, 1001n, 2000n)),
      title: "Rows may be in the table",
      text: /^Rows 1,001 to 2,000 of the file may be in the table\./,
    },
    "one row that may be there": {
      ended: () => Promise.resolve(end(0n, 3n, 3n)),
      title: "Rows may be in the table",
      text: /^Row 3 of the file may be in the table\./,
    },
    "a commit the cancel came too late for": {
      ended: () => Promise.resolve(end(1000n, 0n, 0n)),
      title: "The rows are in the table",
      text: /^1,000 rows of the file were imported/,
    },
    "an end that is not known": {
      ended: () => Promise.reject(new Error("gone")),
      title: "Rows may be in the table",
      text: /could not learn how the import ended/,
    },
  };
  for (const [name, { ended, title, text }] of Object.entries(cases)) {
    it(`tells ${name}`, async () => {
      cancelImport.mockImplementation(ended);
      const error = await endImport(open, cause, true);
      expect(error).toBeInstanceOf(RowsLeft);
      const { left, cancelled } = error as RowsLeft;
      expect(cancelled).toBe(true);
      expect(causeOf(error)).toBe(cause);
      expect(leftTitle(left)).toBe(title);
      expect(leftText(left)).toMatch(text);
    });
  }
});

describe("importedText", () => {
  it("counts the rows, and says so where a trigger skipped some", () => {
    expect(importedText(1n, 1)).toBe("Imported 1 row");
    expect(importedText(1200n, 1200)).toBe("Imported 1,200 rows");
    expect(importedText(1n, 3)).toMatch(/^Imported 1 row of the file's 3\. A trigger /);
  });
});
