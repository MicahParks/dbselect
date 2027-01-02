import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { CellClass, TypeCategory, type ResultColumn } from "~/gen/dbselect/v1/result_pb";
import { dynamoLiteral, partiqlText } from "./dynamo-literal";
import { oracleBlock, oracleHolds, oracleLiteral } from "./oracle-literal";
import {
  bytesLiteral,
  bytesOf,
  hexOf,
  isUTF8,
  textPieces,
  verbatimText,
  type TypedColumn,
} from "./sql-bytes";
import { quoteIdent, sqlLiteral } from "./syntax";
import { trinoLiteral } from "./trino-literal";

/**
 * ValueColumn is what of a column its values' literals follow. page is a table's page's, which holds the whole of a value
 * that a query's result rounds.
 */
export interface ValueColumn extends TypedColumn {
  page?: boolean;
  /** dumped is a column of a dump's or a backup's, whose server the engine is. */
  dumped?: boolean;
}

/** StoredColumn is a column of an INSERT, and where it is a table's, who gives it its values. */
export interface StoredColumn extends ValueColumn, Pick<ResultColumn, "name"> {
  identity?: string;
  generated?: string;
  beyond?: string;
}

/**
 * StoredCell is a value as a result shows it, null for NULL, and what it is where its text does not tell. inexact is why
 * the engine says that its text stores another value.
 */
export interface StoredCell {
  text: string | null;
  class?: CellClass;
  inexact?: string;
}

/** Literal is a value in the engine's SQL, and why the column may store another than the row has. */
export interface Literal {
  sql: string;
  inexact?: string;
}

/** noted is a literal with what is not exact of it, which the statement itself says. */
export function noted({ sql, inexact }: Literal): string {
  return inexact ? `${sql} /* Not exact: ${inexact.replaceAll("*/", "* /")} */` : sql;
}

const OWN_TYPE = "the value's own type is not known";
const DUMP_ZONE = "a TIMESTAMP is in the dump's time zone, mostly UTC";
const DUMP_LANGUAGE = "the type is not known, and a datetime is read in the login's language";
const ANY_TIME = /^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(\.\d+)?$/;
/** The largest FLOAT as a page shows it, whose digits are past it, and the same number as a DOUBLE. */
const LARGEST_FLOAT = "3.4028235e38";
const LARGEST_DOUBLE = "3.4028234663852886e38";
/** FIREBIRD_CHARS is how many characters of text a literal of Firebird's is given, which holds 16,383. */
const FIREBIRD_CHARS = 16_000;
/** SQLITE_NUMBER is a number as SQLite prints it. */
const SQLITE_NUMBER = /^-?(0|[1-9]\d*)(\.\d+(e[+-]\d+)?)?$/;

/**
 * storedLiteral is a value as the engine's SQL takes it in its column, which stores the same value: its type decides,
 * where a string or bytes would be refused or stored as another.
 */
export function storedLiteral(engine: Engine, column: ValueColumn, cell: StoredCell): Literal {
  const dumped = column.dumped && ANY_TIME.test(cell.text ?? "") ? dumpedWhy(engine, column) : "";
  return withWhy(liveLiteral(engine, column, cell), dumped, cell.inexact);
}

/** withWhy is a literal with more reasons that it is not exact, each after the last. */
function withWhy(literal: Literal, ...more: (string | undefined)[]): Literal {
  const inexact = [literal.inexact, ...more].filter(Boolean).join(", and ");
  return inexact ? { ...literal, inexact } : literal;
}

/**
 * dumpedWhy is why a server may take the text of a dump's or a backup's time for another. MySQL and MariaDB read a
 * TIMESTAMP in their session's time zone, and SQL Server a datetime in the login's language, unless its type is known, as
 * it is in a table's page and not in a query's result.
 */
function dumpedWhy(engine: Engine, { page, dataType = "" }: ValueColumn): string {
  switch (engine) {
    case Engine.MYSQL:
    case Engine.MARIADB:
      return page && !/^timestamp/i.test(dataType) ? "" : DUMP_ZONE;
    case Engine.SQLSERVER:
      return page ? "" : DUMP_LANGUAGE;
  }
  return "";
}

function liveLiteral(engine: Engine, column: ValueColumn, cell: StoredCell): Literal {
  const { text: value } = cell;
  if (value === null) {
    return { sql: "NULL" };
  }
  const plain = { sql: sqlLiteral(engine, value, column) };
  const type = (column.dataType ?? "").toLowerCase();
  switch (engine) {
    case Engine.MYSQL:
    case Engine.MARIADB:
      if (cell.class === CellClass.VERBATIM) {
        return { sql: verbatimText(value) };
      }
      return type.startsWith("float") ? mysqlFloat(value, column.page) : plain;
    case Engine.SQLITE:
      return { sql: sqliteLiteral(type, value, cell.class, plain.sql) };
    case Engine.CLICKHOUSE:
      if (/^(variant\(|dynamic)/.test(type)) {
        return { ...plain, inexact: OWN_TYPE };
      }
      return {
        sql:
          cell.class === CellClass.TEXT
            ? sqlLiteral(engine, value)
            : clickHouseLiteral(column.dataType ?? "", value, plain.sql),
      };
    case Engine.SQLSERVER:
      return type === "sql_variant" ? { ...plain, inexact: OWN_TYPE } : plain;
    case Engine.FIREBIRD:
      return bytesOf(engine, column, value) === undefined
        ? firebirdText(column, value, cell.class)
        : plain;
    case Engine.DYNAMODB:
      return dynamoLiteral(column.dataType ?? "", value, cell.class);
    case Engine.TRINO:
      return trinoLiteral(column.dataType ?? "", value) ?? plain;
    case Engine.ORACLE:
      return oracleLiteral(column, value, plain.sql);
    case Engine.ELASTICSEARCH:
    case Engine.OPENSEARCH:
      return { sql: searchLiteral(engine, column, value, plain.sql) };
  }
  return plain;
}

/**
 * searchLiteral is a value as its field's own type: OpenSearch compares text with no number, and finds no date by it. A
 * field's several values are shown as a list, which stays text.
 */
function searchLiteral(engine: Engine, column: ValueColumn, value: string, plain: string): string {
  switch (column.category) {
    case TypeCategory.NUMBER:
      return /^-?\d+(\.\d+)?(e[+-]?\d+)?$/i.test(value) ? value : plain;
    case TypeCategory.BOOL:
      return /^(true|false)$/.test(value) ? value : plain;
    case TypeCategory.DATETIME:
      return searchTime(engine, value, plain);
  }
  return plain;
}

/**
 * mysqlFloat notes each number of a query's result but zero: MySQL and MariaDB send six digits of a FLOAT, and leave out
 * the zeros that end them, so 2500001 is 2.5e+06.
 */
function mysqlFloat(value: string, page?: boolean): Literal {
  const sql = `'${value.replace(new RegExp(`^(-?)${LARGEST_FLOAT}$`), `$1${LARGEST_DOUBLE}`)}'`;
  return !page && /[1-9]/.test(value.replace(/e.*$/, ""))
    ? { sql, inexact: "a result shows six digits of a FLOAT" }
    : { sql };
}

/**
 * sqliteLiteral is what SQLite holds in any column: a number as one, which a column without a type stores apart from its
 * text, and an infinity as a number past the largest, since its word is text in every column.
 */
function sqliteLiteral(type: string, value: string, is: CellClass | undefined, plain: string) {
  if (is === CellClass.ENCODED) {
    return `CAST(x'${value.slice(2)}' AS TEXT)`;
  }
  const textual = /char|clob|text/.test(type) && !type.includes("int");
  if (is === CellClass.NUMBER || (!is && !textual)) {
    if (/^-?Inf$/.test(value)) {
      return value.replace("Inf", "9e999");
    }
    if (SQLITE_NUMBER.test(value)) {
      return value;
    }
  }
  if (/[\0\r]/.test(value)) {
    // A statement ends at a zero byte, and an editor that it is pasted into leaves a carriage return out.
    return `CAST(x'${hexOf(value)}' AS TEXT)`;
  }
  return is === CellClass.TEXT ? `'${value.replaceAll("'", "''")}'` : plain;
}

function searchTime(engine: Engine, value: string, plain: string): string {
  const open = engine === Engine.OPENSEARCH;
  if (/^-?\d+-\d\d-\d\d[T ]/.test(value)) {
    return open ? `TIMESTAMP(${plain})` : `CAST(${plain} AS DATETIME)`;
  }
  if (/^\d\d:\d\d/.test(value)) {
    return open ? `TIME(${plain})` : `CAST(${plain} AS TIME)`;
  }
  return plain;
}

/** clickHouseLiteral casts what is no UTF-8 in a type that is not text, which a result shows as the bytes of its text. */
function clickHouseLiteral(type: string, value: string, plain: string): string {
  const text = { dataType: "String", category: TypeCategory.TEXT };
  const digits = plain.startsWith("unhex(") ? undefined : bytesOf(Engine.CLICKHOUSE, text, value);
  return digits === undefined || /^(lowcardinality\()?(nullable\()?(string|fixedstring)/i.test(type)
    ? plain
    : `CAST(unhex('${digits}') AS ${type})`;
}

function firebirdText(column: ValueColumn, value: string, is?: CellClass): Literal {
  const digits = value.startsWith("\\x") ? value.slice(2) : "";
  if (is === CellClass.ENCODED) {
    return { sql: bytesLiteral(Engine.FIREBIRD, "", digits) ?? "" };
  }
  const [first = "", ...rest] = textPieces(value, FIREBIRD_CHARS, () => 1).map(
    (piece) => `'${piece.replaceAll("'", "''")}'`,
  );
  return {
    sql:
      rest.length === 0
        ? first
        : [`CAST(${first} AS BLOB SUB_TYPE TEXT CHARACTER SET UTF8)`, ...rest].join(" || "),
    ...(column.category === TypeCategory.TEXT &&
      !column.page &&
      !isUTF8(digits) && { inexact: "text that is not UTF-8 is shown as its bytes" }),
  };
}

/** filled reports a column that the server alone gives its values, and refuses or does not store one that it is given. */
function filled(engine: Engine, { dataType = "", identity, generated, beyond }: StoredColumn) {
  return (
    Boolean(generated) ||
    identity === "always" ||
    (engine === Engine.SQLSERVER &&
      (identity === "identity" ||
        dataType.toLowerCase() === "timestamp" ||
        /generated always as /i.test(beyond ?? "")))
  );
}

/** filledColumns are the names of the columns that an INSERT is without, since the server fills them. */
export function filledColumns(engine: Engine, columns: StoredColumn[]): string[] {
  const names = columns.filter((c) => filled(engine, c)).map((c) => c.name);
  // A result of nothing else is of values to put elsewhere.
  return names.length === columns.length ? [] : names;
}

/** leftOut is the line above the INSERTs that names the columns they are without. */
export function leftOut(engine: Engine, names: string[]): string {
  const quoted = names.map((name) => quoteIdent(engine, name)).join(", ");
  return quoted === ""
    ? ""
    : `-- Left out, since the server fills it: ${quoted.replace(LINE_BREAKS, " ")}\n`;
}

/** LINE_BREAKS are what may end a comment's line. */
const LINE_BREAKS = /[\x00-\x1f\x7f\u0085\u2028\u2029]+/g;

/** Held is a row's value in its column. */
export interface Held {
  column: StoredColumn;
  cell: StoredCell;
}

/** storedInsert is a row as an INSERT into table, and whether a value of it may be stored as another. */
export function storedInsert(engine: Engine, table: string, row: Held[]) {
  const held = engine === Engine.ORACLE ? oracleHolds(row) : [];
  const values = row.map(({ column, cell }, i) => {
    const own = held[i]?.value;
    return own ? withWhy(own, cell.inexact) : storedLiteral(engine, column, cell);
  });
  const inexact = values.some((v) => v.inexact !== undefined);
  if (engine === Engine.DYNAMODB) {
    const item = row.map(({ column }, i) => `${partiqlText(column.name)}: ${noted(values[i]!)}`);
    return { sql: `INSERT INTO ${table} VALUE {${item.join(", ")}};`, inexact };
  }
  const names = row.map(({ column }) => quoteIdent(engine, column.name)).join(", ");
  const into = `INTO ${table} (${names}) VALUES (${values.map(noted).join(", ")});`;
  return { sql: oracleBlock(held, insertWords(engine, row) + into), inexact };
}

/** insertWords start an INSERT, with the sql_mode that a value of MySQL's or MariaDB's needs. */
function insertWords(engine: Engine, row: Held[]): string {
  const mysql = engine === Engine.MYSQL;
  const modes = mysql || engine === Engine.MARIADB ? mysqlModes(row) : "";
  if (modes === "") {
    return "INSERT ";
  }
  return mysql
    ? `INSERT /*+ SET_VAR(sql_mode = '${modes}') */ `
    : `SET STATEMENT sql_mode = '${modes}' FOR INSERT `;
}

/**
 * mysqlModes is the sql_mode that a row's INSERT needs, empty where the server's default takes each value: a date with a
 * zero in it or one that no month has, the empty text that stands for a value an ENUM has not, and the 0 of a column that
 * counts up, for which a server gives the next number.
 */
function mysqlModes(row: Held[]): string {
  let strict = true;
  let date = false;
  let zero = false;
  for (const { column, cell } of row) {
    if (cell.text === null) {
      continue;
    }
    if (column.category === TypeCategory.DATETIME) {
      date ||= !aDate(cell.text);
    } else if (column.category === TypeCategory.ENUM) {
      strict &&= cell.text !== "";
    }
    zero ||= column.identity === "auto_increment" && Number(cell.text) === 0;
  }
  if (strict && !date && !zero) {
    return "";
  }
  return [
    strict && "STRICT_TRANS_TABLES",
    (date || !strict) && "ALLOW_INVALID_DATES",
    zero && "NO_AUTO_VALUE_ON_ZERO",
  ]
    .filter(Boolean)
    .join(",");
}

/** aDate reports a text that starts with no date, or with one that a month has. */
function aDate(text: string): boolean {
  const [, year, month, day] = /^(\d{4})-(\d\d)-(\d\d)\b/.exec(text)?.map(Number) ?? [];
  if (year === undefined || month === undefined || day === undefined) {
    return true;
  }
  const leap = year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0);
  const days = [31, leap ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31][month - 1] ?? 0;
  return day >= 1 && day <= days;
}
