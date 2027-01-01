import { describe, expect, it } from "vitest";

import { decode, head, UnreadableText } from "./decode";

const bytes = (...parts: (string | number)[]) =>
  new Blob([Uint8Array.from(parts.flatMap((p) => (typeof p === "string" ? [...Buffer.from(p)] : [p])))]); // prettier-ignore

async function read(file: Blob, encoding: string): Promise<string> {
  let text = "";
  for await (const piece of decode(file, encoding)) {
    text += piece;
  }
  return text;
}

describe("decode", () => {
  const readable: Record<string, { file: Blob; encoding: string; want: string }> = {
    "UTF-8": { file: bytes("1,José\n"), encoding: "utf-8", want: "1,José\n" },
    "UTF-8 with its mark": { file: bytes("\uFEFF1,é\n"), encoding: "utf-8", want: "1,é\n" },
    "Windows-1252": {
      file: bytes("1,Jos", 0xe9, "\n"),
      encoding: "windows-1252",
      want: "1,José\n",
    },
    "Shift JIS": { file: bytes("1,", 0x93, 0x8c, "\n"), encoding: "shift_jis", want: "1,東\n" },
  };
  for (const [name, { file, encoding, want }] of Object.entries(readable)) {
    it(`reads ${name}`, async () => {
      expect(await read(file, encoding)).toBe(want);
    });
  }

  // Each would be imported with other letters than the file has.
  const refused: Record<string, { file: Blob; encoding: string }> = {
    "Windows-1252 as UTF-8": { file: bytes("1,Jos", 0xe9, "\n"), encoding: "utf-8" },
    "a character cut at the file's end": { file: bytes("1,Jos", 0xc3), encoding: "utf-8" },
    "a byte Windows-1252 has no letter for": { file: bytes("1,", 0x81), encoding: "windows-1252" },
    "Windows-1252 as Shift JIS": { file: bytes("gr", 0xfc, "n\n"), encoding: "shift_jis" },
  };
  for (const [name, { file, encoding }] of Object.entries(refused)) {
    it(`refuses ${name}`, async () => {
      await expect(read(file, encoding)).rejects.toThrow(UnreadableText);
    });
  }
});

describe("head", () => {
  const cases: Record<
    string,
    { file: Blob; size?: number; want: { text: string; encoding: string } }
  > = {
    "UTF-8, cut inside a character": {
      file: bytes("a,é"),
      size: 3,
      want: { text: "a,\uFFFD", encoding: "utf-8" },
    },
    "UTF-16 by its mark": {
      file: bytes(0xff, 0xfe, "a", 0),
      want: { text: "a", encoding: "utf-16le" },
    },
    "UTF-16 without one": {
      file: bytes(0, "a", 0, "b"),
      want: { text: "ab", encoding: "utf-16be" },
    },
    nothing: { file: bytes(), want: { text: "", encoding: "utf-8" } },
  };
  for (const [name, { file, size = 100, want }] of Object.entries(cases)) {
    it(name, async () => {
      expect(await head(file, size)).toEqual(want);
    });
  }
});
