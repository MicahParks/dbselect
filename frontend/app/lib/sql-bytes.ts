import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { type ResultColumn, TypeCategory } from "~/gen/dbselect/v1/result_pb";

/** TypedColumn is what of a column its values' literals follow. */
export type TypedColumn = Partial<Pick<ResultColumn, "dataType" | "category">>;

/**
 * ORACLE_LINE is how many bytes a line of a script for Oracle holds: SQL*Plus reads none of more than 2,499 characters.
 */
const ORACLE_LINE = 1000;
/** FIREBIRD_BYTES is how many bytes a literal of Firebird's is given, which holds 65,535 characters. */
const FIREBIRD_BYTES = 30_000;

/** CLICKHOUSE_TEXT are the types of ClickHouse's whose values are text or bytes. */
const CLICKHOUSE_TEXT = /^(lowcardinality\()?(nullable\()?(string|fixedstring\(\d+\))\)*$/;
const SQLSERVER_ANY = /^(sql_variant|hierarchyid|geometry|geography)$/;

/** isUTF8 reports hex whose bytes are text, and what is no hex. */
export function isUTF8(digits: string): boolean {
  if (digits.length % 2 !== 0 || /[^\da-f]/i.test(digits)) {
    return true;
  }
  const bytes = Uint8Array.from({ length: digits.length / 2 }, (_, i) =>
    parseInt(digits.slice(2 * i, 2 * i + 2), 16),
  );
  try {
    new TextDecoder("utf-8", { fatal: true }).decode(bytes);
    return true;
  } catch {
    return false;
  }
}

/**
 * bytesOf is the hex of a value that is bytes, which a result shows as \x and their hex. The column's type says so where
 * it can. It cannot in SQLite, where any column holds bytes beside text; in ClickHouse, whose String shows what is no
 * UTF-8 as bytes; of a BLOB of Firebird's with a type of its owner's; and in the types of SQL Server's that are no bytes
 * by name.
 */
export function bytesOf(engine: Engine, column: TypedColumn, value: string): string | undefined {
  if (!/^\\x[\da-f]*$/i.test(value)) {
    return undefined;
  }
  const digits = value.slice(2);
  const { category } = column;
  if (category === TypeCategory.BINARY) {
    return digits;
  }
  if (digits.length % 2 !== 0 || /[A-F]/.test(digits)) {
    return undefined;
  }
  const type = (column.dataType ?? "").toLowerCase();
  const holds = () => {
    switch (engine) {
      case Engine.SQLITE:
        return true;
      case Engine.FILES:
      case Engine.ACCESS:
      case Engine.ACROSS:
        return category !== TypeCategory.TEXT;
      case Engine.FIREBIRD:
        return category === TypeCategory.OTHER && type.startsWith("blob");
      case Engine.SQLSERVER:
        return SQLSERVER_ANY.test(type);
      case Engine.CLICKHOUSE:
        return CLICKHOUSE_TEXT.test(type) && !isUTF8(digits);
    }
    return false;
  };
  return holds() ? digits : undefined;
}

/**
 * bytesLiteral is bytes as the engine's own literal of them, and undefined where it has none but the text that a result
 * shows, as PostgreSQL has.
 */
export function bytesLiteral(engine: Engine, type: string, digits: string): string | undefined {
  switch (engine) {
    case Engine.MYSQL:
    case Engine.MARIADB:
      // MariaDB compares a BIT with x'01' as the number 0, and with 0x01 as the number 1.
      return type.startsWith("bit") ? `0x${digits}` : `x'${digits}'`;
    case Engine.SQLITE:
    case Engine.FILES:
    case Engine.ACCESS:
    case Engine.ACROSS:
      return `x'${digits}'`;
    case Engine.SQLSERVER:
      return `0x${digits}`;
    case Engine.ORACLE:
      // HEXTORAW('') is NULL, as an empty RAW is.
      return digits === "" && type === "blob"
        ? "EMPTY_BLOB()"
        : `HEXTORAW('${pieces(digits, ORACLE_LINE).join("' ||\n    '")}')`;
    case Engine.FIREBIRD: {
      const cut = pieces(digits, FIREBIRD_BYTES).map((piece) => `x'${piece}'`);
      return cut.length === 1
        ? cut[0]
        : [`CAST(${cut[0]} AS BLOB SUB_TYPE BINARY)`, ...cut.slice(1)].join(" || ");
    }
    case Engine.TRINO:
      // A sketch's type takes its bytes by a cast alone.
      return type === "" || type === "varbinary" ? `X'${digits}'` : `CAST(X'${digits}' AS ${type})`;
    case Engine.CLICKHOUSE:
      return `unhex('${digits}')`;
  }
  return undefined;
}

/** pieces cuts hex into that of n bytes each, the last of what is left. */
export function pieces(digits: string, n: number): string[] {
  const out: string[] = [];
  let at = 0;
  for (; digits.length - at > 2 * n; at += 2 * n) {
    out.push(digits.slice(at, at + 2 * n));
  }
  return [...out, digits.slice(at)];
}

/** textPieces cuts a text into those of at most n each, as size counts a character. */
export function textPieces(value: string, n: number, size: (char: string) => number): string[] {
  const out: string[] = [];
  let from = 0;
  let at = 0;
  let held = 0;
  for (const char of value) {
    const more = size(char);
    if (held + more > n) {
      out.push(value.slice(from, at));
      from = at;
      held = 0;
    }
    at += char.length;
    held += more;
  }
  return [...out, value.slice(from)];
}

const encoder = new TextEncoder();

/** hexOf is the hex of a text's bytes in UTF-8. */
export function hexOf(text: string): string {
  return Array.from(encoder.encode(text), (b) => b.toString(16).padStart(2, "0")).join("");
}

/**
 * verbatimText is a text for MySQL and MariaDB by its bytes, which every session reads alike: one takes a backslash in
 * '…' as itself, and another as an escape.
 */
export function verbatimText(text: string): string {
  return `_utf8mb4 x'${hexOf(text)}'`;
}

/** utf8Length is how many bytes a text is in UTF-8. */
export function utf8Length(text: string): number {
  return encoder.encode(text).length;
}
