import { CellClass } from "~/gen/dbselect/v1/result_pb";
import type { Literal, StoredCell } from "./sql-literal";

const NUMBER = /^[-+]?(\d+\.?\d*|\.\d+)(e[-+]?\d+)?$/i;
const BASE64 = /^(?:[A-Za-z\d+/]{4})*(?:[A-Za-z\d+/]{2}==|[A-Za-z\d+/]{3}=)?$/;

export function partiqlText(text: string): string {
  return `'${text.replaceAll("'", "''")}'`;
}

/** partiql is JSON as PartiQL writes it, which quotes a text otherwise. */
export function partiql(json: string): string {
  return json.replace(/"(?:[^"\\]|\\.)*"/g, (s) => partiqlText(JSON.parse(s) as string));
}

/**
 * dynamoLiteral is a value as PartiQL writes it, as the first of its attribute's types that reads its text, since
 * DynamoDB keeps a number apart from its text.
 */
export function dynamoLiteral(kinds: string, text: string, is: StoredCell["class"]): Literal {
  const read = is === CellClass.TEXT ? undefined : kindOf(kinds.split(" | "), text);
  if (read === null) {
    return { sql: "NULL", inexact: "PartiQL has no literal of bytes" };
  }
  return read !== undefined && is === CellClass.ENCODED
    ? { sql: read, inexact: "a set or bytes in a document are shown as a list or text" }
    : { sql: read ?? partiqlText(text) };
}

/** kindOf is a text as the first of kinds that reads it, null for bytes, and undefined where none but a text's does. */
function kindOf(kinds: string[], text: string): string | null | undefined {
  for (const kind of kinds) {
    if (
      (kind === "N" && NUMBER.test(text)) ||
      (kind === "BOOL" && (text === "true" || text === "false"))
    ) {
      return text;
    }
    if ((kind === "B" && BASE64.test(text)) || (kind === "BS" && opens(text, "["))) {
      return null;
    }
    if ((kind === "M" && opens(text, "{")) || (kind === "L" && opens(text, "["))) {
      return partiql(text);
    }
    if ((kind === "SS" || kind === "NS") && opens(text, "[")) {
      if ((kind === "SS") === text.startsWith('["')) {
        return `<<${partiql(text.slice(1, -1))}>>`;
      }
    }
  }
  return undefined;
}

function opens(text: string, by: string): boolean {
  if (!text.startsWith(by)) {
    return false;
  }
  try {
    JSON.parse(text);
    return true;
  } catch {
    return false;
  }
}
