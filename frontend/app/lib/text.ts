/** utf16Index converts a Unicode code point offset into a UTF-16 code unit offset within text. */
export function utf16Index(text: string, codePoints: number): number {
  let units = 0;
  let remaining = codePoints;
  for (const ch of text) {
    if (remaining <= 0) {
      break;
    }
    units += ch.length;
    remaining--;
  }
  return units;
}

/** codePointIndex converts a UTF-16 code unit offset into a Unicode code point offset. */
export function codePointIndex(text: string, units: number): number {
  let count = 0;
  let i = 0;
  while (i < units && i < text.length) {
    const code = text.charCodeAt(i);
    i += code >= 0xd800 && code <= 0xdbff ? 2 : 1;
    count++;
  }
  return count;
}

/**
 * sameSpot is where a cursor at offset in text belongs in its formatted form: after as many characters that are
 * not white space, which is all a format leaves in place.
 */
export function sameSpot(text: string, formatted: string, offset: number): number {
  let ahead = text.slice(0, offset).replace(/\s/g, "").length;
  let spot = 0;
  while (spot < formatted.length && ahead > 0) {
    if (!/\s/.test(formatted[spot]!)) {
      ahead--;
    }
    spot++;
  }
  return spot;
}

/** Change is one replacement in a text. */
export interface Change {
  from: number;
  to: number;
  insert: string;
}

/** changeBetween is the smallest single replacement that makes one text the other. */
export function changeBetween(before: string, after: string): Change {
  const shorter = Math.min(before.length, after.length);
  let from = 0;
  while (from < shorter && before[from] === after[from]) {
    from++;
  }
  let tail = 0;
  while (
    tail < shorter - from &&
    before[before.length - 1 - tail] === after[after.length - 1 - tail]
  ) {
    tail++;
  }
  return { from, to: before.length - tail, insert: after.slice(from, after.length - tail) };
}

// What does not print and could make a text read as another: controls but the tab and the line's end, marks that turn
// the direction of what follows, characters of no width, and those no font knows.
const UNSEEN = /\r(?!\n)|[^\P{C}\t\r\n]|[\u2028\u2029\u115f\u1160\u3164\uffa0]/gu;

/** Shown is a run of a text: its own characters, or the code points of ones that do not show, as "U+202E". */
export interface Shown {
  text: string;
  unseen: boolean;
}

/** revealed is text with every character that does not show written as its code point. */
export function revealed(text: string): Shown[] {
  const runs: Shown[] = [];
  let at = 0;
  for (const match of text.matchAll(UNSEEN)) {
    if (match.index > at) {
      runs.push({ text: text.slice(at, match.index), unseen: false });
    }
    const code = match[0].codePointAt(0) ?? 0;
    runs.push({ text: `U+${code.toString(16).toUpperCase().padStart(4, "0")}`, unseen: true });
    at = match.index + match[0].length;
  }
  if (at < text.length) {
    runs.push({ text: text.slice(at), unseen: false });
  }
  return runs;
}

const formatter = new Intl.NumberFormat();

export function formatCount(n: number | bigint): string {
  return formatter.format(n);
}

/** countOf is a count and its noun: "1 chart", "3 charts", "2 saved queries". */
export function countOf(n: number, one: string, many = `${one}s`): string {
  return `${formatCount(n)} ${n === 1 ? one : many}`;
}

/** listOf joins words as a sentence does: "a", "a and b", "a, b, and c". */
export function listOf(words: string[]): string {
  return words.length < 3
    ? words.join(" and ")
    : `${words.slice(0, -1).join(", ")}, and ${words.at(-1)}`;
}

export function formatBytes(n: number | bigint): string {
  let value = Number(n);
  const units = ["B", "kB", "MB", "GB", "TB"];
  let i = 0;
  while (value >= 1000 && i < units.length - 1) {
    value /= 1000;
    i++;
  }
  return `${value < 10 && i > 0 ? value.toFixed(1) : Math.round(value)} ${units[i]}`;
}

export function formatDuration(ms: number | bigint): string {
  const value = Number(ms);
  if (value < 1000) {
    return `${value} ms`;
  }
  if (value < 60_000) {
    return `${(value / 1000).toFixed(value < 10_000 ? 2 : 1)} s`;
  }
  const minutes = Math.floor(value / 60_000);
  const seconds = Math.round((value % 60_000) / 1000);
  return `${minutes} min ${seconds} s`;
}

/** lineBreak is the one line break a text has throughout, "\n" where it has none, or undefined where they differ. */
export function lineBreak(text: string): string | undefined {
  const breaks = new Set(text.match(/\r\n?|\n/g) ?? ["\n"]);
  return breaks.size === 1 ? [...breaks][0] : undefined;
}

/**
 * withBreaksOf gives an edited text the line breaks of the text it was made from, since an editor ends every line
 * with "\n". One that differs in nothing else is the text it was made from.
 */
export function withBreaksOf(from: string, edited: string): string {
  const plain = (text: string) => text.replace(/\r\n?/g, "\n");
  const lines = plain(edited);
  return lines === plain(from) ? from : lines.replaceAll("\n", lineBreak(from) ?? "\n");
}
