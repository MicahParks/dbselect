import { sqlDialect } from "~/editor/dialects";

const NAMES = ["Identifier", "QuotedIdentifier", "CompositeIdentifier"];
/** WORDS are names too, where a dialect counts a column's or a table's name among its words, as name and type. */
const WORDS = ["Keyword", "Type"];
/** NOT_TABLES are the words that may follow FROM and name no table. */
const NOT_TABLES = ["only", "lateral", "table", "unnest", "values", "select", "dual"];
/** AFTER are the words that may follow the one table, each beginning a clause that takes rows away or sorts them. */
const AFTER = ["where", "order", "limit", "offset", "fetch", "for", "with", "final", "prewhere", "rows"]; // prettier-ignore
/** OTHER are the words after which a row is not one of the table's, or not of it alone. */
const OTHER = ["join", "union", "intersect", "except", "minus", "group", "having", "connect", "into"]; // prettier-ignore

/**
 * sourceTable is the table a statement's rows are of, written as the statement writes it, or undefined where it
 * does not select plain columns of one table: an INSERT of its rows can name that table and no other. It reads
 * the statement's outer words alone, and answers nothing for any it does not know.
 */
export function sourceTable(statement: string, dialect: string): string | undefined {
  const tree = sqlDialect(dialect).language.parser.parse(statement);
  const statements = tree.topNode.getChildren("Statement");
  const only = statements[0];
  if (!only || statements.length > 1) {
    return undefined;
  }
  const tokens: (typeof only)[] = [];
  for (let node = only.firstChild; node; node = node.nextSibling) {
    if (node.type.isError) {
      return undefined;
    }
    if (![";", "LineComment", "BlockComment"].includes(node.name)) {
      tokens.push(node);
    }
  }
  const text = (node: typeof only) => statement.slice(node.from, node.to);
  const word = (at: number) => {
    const node = tokens[at];
    return node && WORDS.includes(node.name) ? text(node).toLowerCase() : "";
  };
  const named = (at: number) => [...NAMES, ...WORDS].includes(tokens[at]?.name ?? "");

  if (word(0) !== "select") {
    return undefined;
  }
  let at = 1;
  if (word(at) === "distinct" || word(at) === "all") {
    at++;
  }
  if (word(at) === "top" && ["Number", "Parens"].includes(tokens[at + 1]?.name ?? "")) {
    at += 2;
  }
  for (;;) {
    const every = () => tokens[at]?.name === "Operator" && text(tokens[at]!) === "*";
    if (every()) {
      at++;
    } else if (named(at) && word(at) !== "from") {
      const all = text(tokens[at]!).endsWith(".");
      at++;
      if (all) {
        if (!every()) {
          return undefined;
        }
        at++;
      }
    } else {
      return undefined;
    }
    if (word(at) === "from") {
      at++;
      break;
    }
    const comma = tokens[at++];
    if (comma?.name !== "Punctuation" || text(comma) !== ",") {
      return undefined;
    }
  }
  const table = tokens[at];
  if (!table || !named(at) || NOT_TABLES.includes(word(at)) || text(table).endsWith(".")) {
    return undefined;
  }
  at++;
  if (word(at) === "as") {
    at++;
  }
  if (NAMES.includes(tokens[at]?.name ?? "")) {
    at++;
  }
  if (at < tokens.length && !AFTER.includes(word(at))) {
    return undefined;
  }
  return tokens.some((_, i) => i >= at && OTHER.includes(word(i))) ? undefined : text(table);
}
