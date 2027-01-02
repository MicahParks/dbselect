import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { type ResultColumn, TypeCategory } from "~/gen/dbselect/v1/result_pb";

/** TypedColumn is what of a column its values' literals follow. */
export type TypedColumn = Partial<Pick<ResultColumn, "dataType" | "category">>;

/**
 * ORACLE_BYTES is the most bytes a literal of Oracle's SQL holds, and ORACLE_LINE how many a line of a script does:
 * SQL*Plus reads none of more than 2,499 characters.
 */
const ORACLE_BYTES = 2000;
const ORACLE_LINE = 1000;
/** FIREBIRD_BYTES is how many bytes a literal of Firebird's is given, which holds 65,535 characters. */
const FIREBIRD_BYTES = 30_000;

/** CLICKHOUSE_TEXT are the types of ClickHouse's whose values are text or bytes. */
const CLICKHOUSE_TEXT = /^(lowcardinality\()?(nullable\()?(string|fixedstring\(\d+\))\)*$/;
const SQLSERVER_ANY = /^(sql_variant|hierarchyid|geometry|geography)$/;

function isUTF8(digits: string): boolean {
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

/**
 * oracleInsert is a row's INSERT, which literals holds the values of, in a PL/SQL block where values are bytes that no
 * literal of Oracle's SQL holds: each is a variable of the block's.
 */
export function oracleInsert(
  columns: TypedColumn[],
  values: (string | null)[],
  insert: (literals: (string | undefined)[]) => string,
): string {
  const long = values.map((value, i) => {
    const digits = value === null ? undefined : bytesOf(Engine.ORACLE, columns[i] ?? {}, value);
    return digits !== undefined && digits.length > 2 * ORACLE_BYTES ? digits : undefined;
  });
  let count = 0;
  const names = long.map((digits) => (digits === undefined ? undefined : `bytes${++count}`));
  if (count === 0) {
    return insert([]);
  }
  const held = long.flatMap((digits, i) =>
    digits === undefined ? [] : [{ digits, name: names[i] }],
  );
  return [
    "DECLARE",
    ...held.map(({ name }) => `  ${name} BLOB;`),
    "BEGIN",
    ...held.flatMap(({ digits, name }) => [
      `  DBMS_LOB.CREATETEMPORARY(${name}, TRUE);`,
      ...pieces(digits, ORACLE_LINE).map(
        (piece) => `  DBMS_LOB.WRITEAPPEND(${name}, ${piece.length / 2}, HEXTORAW('${piece}'));`,
      ),
    ]),
    `  ${insert(names)}`,
    "END;",
    "/",
  ].join("\n");
}
