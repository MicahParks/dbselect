/**
 * TrinoType is a type of Trino's as its name spells it: base is the type without its parameters, in lower case, args an
 * array's element, a map's key and value, or a row's fields.
 */
export interface TrinoType {
  base: string;
  params: string[];
  args: TrinoType[];
}

/** FOLLOWS are the words after a type's first that belong to it, and not to a field of the first's name. */
const FOLLOWS = /^(with|without|to|precision)(?![^\s(])/i;
const INTERVAL = /^interval\s+(year|month|day|hour|minute|second)(?![^\s(])/i;

export function trinoType(name: string): TrinoType {
  const text = name.trim();
  const open = text.indexOf("(");
  const end = open < 0 ? -1 : closing(text, open);
  if (end < 0) {
    return { base: text.toLowerCase(), params: [], args: [] };
  }
  const head = text.slice(0, open).trim().toLowerCase();
  const inner = split(text.slice(open + 1, end));
  if (head === "array" || head === "map" || head === "row") {
    const types = head === "row" ? inner.map(fieldType) : inner;
    return { base: head, params: [], args: types.map(trinoType) };
  }
  if (head.startsWith("interval")) {
    return { base: text.toLowerCase(), params: [], args: [] };
  }
  return { base: head + text.slice(end + 1).toLowerCase(), params: inner, args: [] };
}

/** closing is the place of the parenthesis that closes the one at open, or -1. */
function closing(text: string, open: number): number {
  let depth = 0;
  let quoted = false;
  for (let i = open; i < text.length; i++) {
    if (text[i] === '"') {
      quoted = !quoted;
    } else if (!quoted && text[i] === "(") {
      depth++;
    } else if (!quoted && text[i] === ")" && --depth === 0) {
      return i;
    }
  }
  return -1;
}

/** split divides a type's parameters at the commas outside parentheses and quoted names. */
function split(text: string): string[] {
  const out: string[] = [];
  let depth = 0;
  let quoted = false;
  let start = 0;
  for (let i = 0; i < text.length; i++) {
    const at = text[i];
    if (at === '"') {
      quoted = !quoted;
    } else if (!quoted && (at === "(" || at === ")")) {
      depth += at === "(" ? 1 : -1;
    } else if (!quoted && at === "," && depth === 0) {
      out.push(text.slice(start, i).trim());
      start = i + 1;
    }
  }
  return [...out, text.slice(start).trim()];
}

/** fieldType is a row's field without its name, quoted or bare, which it may not have. */
function fieldType(field: string): string {
  const quoted = /^"(?:[^"]|"")*"/.exec(field);
  if (quoted) {
    return field.slice(quoted[0].length).trim();
  }
  const [, first = "", rest = ""] = /^(\S+)\s+([^]+)$/.exec(field) ?? [];
  return first === "" || first.includes("(") || FOLLOWS.test(rest) || INTERVAL.test(field)
    ? field
    : rest;
}
