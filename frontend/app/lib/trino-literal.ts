import type { Literal } from "./sql-literal";
import { trinoType, type TrinoType } from "./trino-type";

/**
 * TYPED are the types of Trino's whose literal is their name ahead of a text: it makes nothing else of a text, so an
 * INSERT refuses one in a column of theirs.
 */
const TYPED =
  /^(boolean|tinyint|smallint|bigint|real|double|decimal|char|json|uuid|ipaddress|date|time|timestamp)( with time zone)?$/;

/** ARGUMENTS is how many elements an ARRAY[…] is given, which takes 254. */
const ARGUMENTS = 250;

const NOT_SHOWN = "no literal is made of the value shown";

/**
 * trinoLiteral is a value as its type's own literal. An array, a map, or a row, which are shown as JSON, is made of the
 * literals of what it holds, and cast to the column's type. It is undefined for a type whose text is all there is.
 */
export function trinoLiteral(dataType: string, value: string): Literal | undefined {
  const type = trinoType(dataType);
  if (/^(array|map|row)$/.test(type.base)) {
    const held = nested(type, value);
    return held
      ? { sql: `CAST(${held.sql} AS ${dataType})`, inexact: held.inexact }
      : { sql: "NULL", inexact: NOT_SHOWN };
  }
  if (type.base === "qdigest" && type.params.length === 0) {
    return {
      sql: `CAST(X'${value.replace(/^\\x/, "")}' AS qdigest(double))`,
      inexact: "a result does not show what a qdigest is of",
    };
  }
  return scalar(type, value);
}

function scalar({ base, params }: TrinoType, value: string): Literal | undefined {
  const shown = `'${value.replaceAll("'", "''")}'`;
  const typed = TYPED.exec(base)?.[1];
  if (typed) {
    const fraction = /^[^.]*\.?(\d*)/.exec(value)?.[1]?.length ?? 0;
    return {
      sql: `${typed.toUpperCase()} ${shown}`,
      ...(typed.startsWith("time") &&
        fraction < Number(params[0]) && {
          inexact: "a result shows nine digits of a second's fraction",
        }),
    };
  }
  if (base === "integer") {
    return { sql: value };
  }
  if (base === "varchar") {
    return { sql: shown };
  }
  if (base === "varbinary") {
    return value.startsWith("\\x") ? { sql: `X'${value.slice(2)}'` } : undefined;
  }
  if (base.startsWith("interval")) {
    return {
      sql: `INTERVAL ${shown} ${base.includes("day") ? "DAY TO SECOND" : "YEAR TO MONTH"}`,
    };
  }
  return undefined;
}

/** nested is what an array, a map, or a row holds, undefined where its JSON does not tell a value. */
function nested(type: TrinoType, json: string): Literal | undefined {
  const { base, args } = type;
  if (json === "null") {
    return {
      sql: "NULL",
      ...(base === "json" && { inexact: "NULL and JSON's null are shown alike" }),
    };
  }
  if (base !== "array" && base !== "map" && base !== "row") {
    return scalar(
      type,
      base !== "json" && json.startsWith('"') ? (JSON.parse(json) as string) : json,
    );
  }
  const { names, items } = members(json);
  const held = (of: TrinoType) =>
    joined(
      items.map((item) => nested(of, item)),
      ARGUMENTS,
    );
  if (base === "array") {
    return json.startsWith("[") && args[0] ? held(args[0]) : undefined;
  }
  if (base === "map") {
    const [key, value] = args;
    if (!key || !value) {
      return undefined;
    }
    // A map's key is its text whatever its type is: that of an array or a row is none that is read back.
    const keys = joined(
      names.map((name) => scalar(key, name)),
      ARGUMENTS,
    );
    const values = held(value);
    return (
      keys &&
      values && {
        sql: `MAP(${keys.sql}, ${values.sql})`,
        inexact: values.inexact ?? keys.inexact,
      }
    );
  }
  if (items.length !== args.length) {
    return undefined;
  }
  const fields = joined(
    items.map((item, i) => nested(args[i]!, item)),
    Infinity,
  );
  return fields && { ...fields, sql: `ROW(${fields.sql.slice("ARRAY[".length, -1)})` };
}

/** joined is literals as an array's, in as many ARRAY[…] as hold them of `most` each. */
function joined(literals: (Literal | undefined)[], most: number): Literal | undefined {
  let sql = "ARRAY[";
  let inexact: string | undefined;
  for (const [i, literal] of literals.entries()) {
    if (!literal) {
      return undefined;
    }
    sql += (i === 0 ? "" : i % most === 0 ? "] || ARRAY[" : ", ") + literal.sql;
    inexact = literal.inexact ?? inexact;
  }
  return { sql: `${sql}]`, inexact };
}

/** members are an array's items, or an object's values with their names, a name as often as it is there. */
function members(json: string): { names: string[]; items: string[] } {
  const names: string[] = [];
  const items: string[] = [];
  const object = json.startsWith("{");
  const tokens = /"[^"\\]*(?:\\[^][^"\\]*)*"|[[\]{},:]/g;
  let depth = 0;
  let start = 1;
  for (let token = tokens.exec(json); token; token = tokens.exec(json)) {
    const at = token[0];
    if (at === "[" || at === "{") {
      depth++;
    } else if (at === ":" && depth === 1 && object && names.length === items.length) {
      names.push(JSON.parse(json.slice(start, token.index)) as string);
      start = token.index + 1;
    } else if (at === "]" || at === "}" || (at === "," && depth === 1)) {
      if (at === "," || --depth === 0) {
        const item = json.slice(start, token.index).trim();
        if (item !== "") {
          items.push(item);
        }
        start = token.index + 1;
      }
    }
  }
  return { names, items };
}
