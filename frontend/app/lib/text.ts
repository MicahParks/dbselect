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
