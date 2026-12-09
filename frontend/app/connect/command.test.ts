import { describe, expect, it } from "vitest";

import { joinCommand, splitCommand } from "./command";

describe("splitCommand", () => {
  const cases: Record<string, [string, string[]]> = {
    "splits on spaces": ["op read op://Prod/db/password", ["op", "read", "op://Prod/db/password"]],
    "takes any run of white space as one": ["  pass \t show   db  ", ["pass", "show", "db"]],
    "keeps a double-quoted part whole": [
      'op read "op://Prod/my db/password"',
      ["op", "read", "op://Prod/my db/password"],
    ],
    "keeps a single-quoted part whole, its double quotes too": [
      `sh -c 'pass show db | grep "^url"'`,
      ["sh", "-c", 'pass show db | grep "^url"'],
    ],
    "joins parts that touch": [`--name='my db'.prod`, ["--name=my db.prod"]],
    "takes an empty pair of quotes as an empty argument": [`bw get "" x`, ["bw", "get", "", "x"]],
    "leaves a backslash alone, so a Windows path survives": [
      String.raw`C:\tools\op.exe read "C:\Program Files\x"`,
      [String.raw`C:\tools\op.exe`, "read", String.raw`C:\Program Files\x`],
    ],
    "expands nothing": ["echo $HOME ~ | *", ["echo", "$HOME", "~", "|", "*"]],
    "runs a quote that is never closed to the end": [`pass show "my db`, ["pass", "show", "my db"]],
    "has nothing for an empty line": ["   ", []],
  };
  for (const [name, [line, argv]] of Object.entries(cases)) {
    it(name, () => {
      expect(splitCommand(line)).toEqual(argv);
    });
  }
});

describe("joinCommand", () => {
  it("writes the line as it would be typed", () => {
    expect(joinCommand(["op", "read", "op://Prod/my db/password"])).toBe(
      'op read "op://Prod/my db/password"',
    );
    expect(joinCommand(["sh", "-c", 'pass show db | grep "^url"'])).toBe(
      `sh -c 'pass show db | grep "^url"'`,
    );
  });

  it("splits back into the arguments it was given", () => {
    for (const argv of [
      ["op", "read", "op://Prod/db/password"],
      ["a b", "", "it's", 'say "hi"', `it's "both"`, `"`, `'`, " ", "tab\there"],
      [String.raw`C:\Program Files\1Password CLI\op.exe`, "read", "op://Prod/db/password"],
      [],
    ]) {
      expect(splitCommand(joinCommand(argv))).toEqual(argv);
    }
  });
});
