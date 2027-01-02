import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { bytesOf, pieces, textPieces, utf8Length, type TypedColumn } from "./sql-bytes";
import type { Literal, StoredCell } from "./sql-literal";

/**
 * RAW is the most bytes a literal of Oracle's SQL holds, and CHARS of text. LINE is how many a line of a script does:
 * SQL*Plus reads none of more than 2,499 characters. LONGEST is the most bytes a variable of PL/SQL's holds that is no
 * LOB, the only one a LONG takes.
 */
const RAW = 2000;
const CHARS = 4000;
const LINE = 1000;
const LONGEST = 32_767;

/** FILE is a BFILE as a result shows it, the expression that makes one. */
const FILE = /^bfilename\('[^']*', '[^']*'\)$/;
const NUMBER = /^-?(\d+(\.\d*)?|\.\d+)(e[+-]?\d+)?$/i;

/** oracleType is a type's name without its parameters, and what of a text makes a value of it. */
function oracleType(dataType = ""): { base: string; made: (text: string) => string } {
  const type = dataType.toLowerCase();
  const open = type.indexOf("(");
  const base = (open < 0 ? type : type.slice(0, open)).trim();
  switch (base) {
    case "xmltype":
      return { base, made: (text) => `XMLTYPE(${text})` };
    case "json":
      return { base, made: (text) => `JSON(${text} EXTENDED)` };
  }
  return { base, made: (text) => text };
}

/** oracleLiteral is a date, a time, or a number as a literal that no session's formats change. */
export function oracleLiteral(column: TypedColumn, value: string, plain: string): Literal {
  const { base, made } = oracleType(column.dataType);
  if (/^(number|float|integer)$/.test(base)) {
    return { sql: NUMBER.test(value) ? value : plain };
  }
  if (base === "bfile") {
    return { sql: FILE.test(value) ? value : plain };
  }
  if (base === "binary_float" || base === "binary_double") {
    return { sql: oracleFloat(base, value, plain) };
  }
  if (base === "date" || base.startsWith("timestamp")) {
    if (value.startsWith("-") && !/ time zone$/i.test(column.dataType ?? "")) {
      return { sql: `TO_TIMESTAMP('${value}', 'SYYYY-MM-DD HH24:MI:SSXFF')` };
    }
    return { sql: `${/^\d{4}-\d\d-\d\d$/.test(value) ? "DATE" : "TIMESTAMP"} '${value}'` };
  }
  const digits = bytesOf(Engine.ORACLE, column, value);
  if (digits !== undefined) {
    // A row's INSERT takes as many from a variable.
    return digits.length > 2 * RAW
      ? { sql: plain, inexact: "Oracle's SQL holds no literal of more than 2,000 bytes" }
      : { sql: plain };
  }
  return { sql: made(oracleText(base, base === "xmltype" ? keepBlank(value) : value)) };
}

function oracleFloat(base: string, value: string, plain: string): string {
  const sign = value.startsWith("-") ? "-" : "";
  const constant = { nan: "_NAN", inf: "_INFINITY", "+inf": "_INFINITY", infinity: "_INFINITY" }[
    value.slice(sign.length).toLowerCase()
  ];
  if (constant) {
    return sign + base.toUpperCase() + constant;
  }
  return NUMBER.test(value) ? value + (base === "binary_float" ? "f" : "d") : plain;
}

/** oracleText is a text as one literal, or as the CLOB that several make. */
function oracleText(base: string, value: string): string {
  if (value === "" && /^n?clob$/.test(base)) {
    // '' is NULL.
    return "EMPTY_CLOB()";
  }
  const [first = "", ...rest] = textPieces(value, CHARS, utf8Length).map(quoted);
  return rest.length === 0
    ? first
    : [`${base === "nclob" ? "TO_NCLOB" : "TO_CLOB"}(${first})`, ...rest].join(" || ");
}

/**
 * BLANK is an element of white space alone: its start, and the white space. A comment, a CDATA section, or an
 * instruction is matched ahead of it, whole, and holds no element.
 */
const BLANK =
  /<!--[^]*?-->|<!\[CDATA\[[^]*?\]\]>|<\?[^]*?\?>|(<[^\s<>/!?"'=]+(?:\s+[^\s<>/"'=]+\s*=\s*(?:"[^"]*"|'[^']*'))*\s*>)([ \t\r\n]+)<\//g;

/**
 * keepBlank is a document whose elements of white space alone have it as character references. Oracle empties them as it
 * reads a text, and keeps what a reference names.
 */
export function keepBlank(text: string): string {
  return text.replace(BLANK, (found: string, start?: string, space: string = "") =>
    start === undefined
      ? found
      : start +
        space.replace(/\r\n?|[ \t\n]/g, (c) => `&#${c[0] === "\r" ? 10 : c.charCodeAt(0)};`) +
        "</",
  );
}

const quoted = (text: string) => `'${text.replaceAll("'", "''")}'`;

/**
 * OracleHeld is a cell that no literal of Oracle's SQL holds, which a row's INSERT takes from a variable of a block,
 * declared and then filled. A cell that a block holds neither has none.
 */
export interface OracleHeld {
  value: Literal;
  declared?: string;
  fill: string[];
}

/** oracleHolds are a row's cells of that kind, each in its column's place. */
export function oracleHolds(
  row: { column: TypedColumn; cell: StoredCell }[],
): (OracleHeld | undefined)[] {
  const counts = { bytes: 0, text: 0 };
  return row.map(({ column, cell: { text } }) => {
    if (text === null || (text.length <= CHARS && utf8Length(text) <= CHARS)) {
      return undefined;
    }
    const { base, made } = oracleType(column.dataType);
    const digits = bytesOf(Engine.ORACLE, column, text);
    if (digits !== undefined && digits.length <= 2 * RAW) {
      return undefined;
    }
    const long = digits === undefined ? /^(long|n?varchar2|n?char)$/.test(base) : base !== "blob";
    if (long && (digits === undefined ? utf8Length(text) : digits.length / 2) > LONGEST) {
      const inexact = `no statement holds a ${base.toUpperCase()} of more than 32,767 bytes`;
      return { value: { sql: "NULL", inexact }, fill: [] };
    }
    const kind = digits === undefined ? "text" : "bytes";
    const name = `${kind}${++counts[kind]}`;
    if (digits === undefined) {
      const as = long ? `VARCHAR2(${LONGEST})` : base === "nclob" ? "NCLOB" : "CLOB";
      return {
        value: { sql: made(name) },
        declared: `${name} ${as}`,
        fill: textPieces(base === "xmltype" ? keepBlank(text) : text, LINE, utf8Length).map(
          (p) => `${name} := ${name} || ${quoted(p)};`,
        ),
      };
    }
    const cut = pieces(digits, LINE);
    return {
      value: { sql: name },
      declared: `${name} ${long ? `RAW(${LONGEST})` : "BLOB"}`,
      fill: long
        ? cut.map((p) => `${name} := UTL_RAW.CONCAT(${name}, HEXTORAW('${p}'));`)
        : [
            `DBMS_LOB.CREATETEMPORARY(${name}, TRUE);`,
            ...cut.map((p) => `DBMS_LOB.WRITEAPPEND(${name}, ${p.length / 2}, HEXTORAW('${p}'));`),
          ],
    };
  });
}

/** oracleBlock is a row's INSERT, in the PL/SQL block that holds such cells where it has one. */
export function oracleBlock(held: (OracleHeld | undefined)[], insert: string): string {
  const declared = held.flatMap((h) => (h?.declared ? [`  ${h.declared};`] : []));
  if (declared.length === 0) {
    return insert;
  }
  const fill = held.flatMap((h) => h?.fill ?? []).map((line) => `  ${line}`);
  return ["DECLARE", ...declared, "BEGIN", ...fill, `  ${insert}`, "END;", "/"].join("\n");
}
