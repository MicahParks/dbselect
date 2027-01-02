import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { reserved } from "./reserved";
import { bytesLiteral, bytesOf, type TypedColumn } from "./sql-bytes";

function mysqlFamily(engine: Engine): boolean {
  return engine === Engine.MYSQL || engine === Engine.MARIADB;
}

function postgresFamily(engine: Engine): boolean {
  return engine === Engine.POSTGRESQL || engine === Engine.COCKROACHDB;
}

/** backslashes is an engine whose strings take a backslash as an escape. */
function backslashes(engine: Engine): boolean {
  return mysqlFamily(engine) || engine === Engine.CLICKHOUSE;
}

/**
 * quoteIdent quotes a name as the engine's SQL does: in backticks on MySQL, MariaDB, ClickHouse, and OpenSearch,
 * whose double quotes make a string, brackets on SQL Server, double quotes elsewhere.
 */
export function quoteIdent(engine: Engine, name: string): string {
  if (engine === Engine.SQLSERVER) {
    return `[${name.replaceAll("]", "]]")}]`;
  }
  if (engine === Engine.CLICKHOUSE) {
    return `\`${name.replaceAll("\\", "\\\\").replaceAll("`", "\\`")}\``;
  }
  const q = mysqlFamily(engine) || engine === Engine.OPENSEARCH ? "`" : '"';
  return q + name.replaceAll(q, q + q) + q;
}

/**
 * fold is a bare name as the engine's catalog keeps it: PostgreSQL and CockroachDB lower its case, Oracle and
 * Firebird raise it, and the others keep it.
 */
export function fold(engine: Engine, name: string): string {
  switch (engine) {
    case Engine.POSTGRESQL:
    case Engine.COCKROACHDB:
      return name.toLowerCase();
    case Engine.ORACLE:
    case Engine.FIREBIRD:
      return name.toUpperCase();
  }
  return name;
}

/** bareIdent is a name as the engine's SQL takes it, in quotes only where it would be read as another without them. */
export function bareIdent(engine: Engine, name: string): string {
  const first = engine === Engine.ORACLE || engine === Engine.FIREBIRD ? "[A-Za-z]" : "[A-Za-z_]";
  const bare =
    new RegExp(`^${first}[A-Za-z0-9_]*$`).test(name) &&
    fold(engine, name) === name &&
    !reserved(engine, name);
  return bare ? name : quoteIdent(engine, name);
}

/**
 * filedSchemas is an engine whose schemas are where the app files its objects and not names its SQL takes:
 * Firebird 5's PUBLIC and SYSTEM, DynamoDB's region, a search cluster, and the main of data files and of an Access
 * database.
 */
export function filedSchemas(engine: Engine): boolean {
  return [
    Engine.FIREBIRD,
    Engine.DYNAMODB,
    Engine.ELASTICSEARCH,
    Engine.OPENSEARCH,
    Engine.FILES,
    Engine.ACCESS,
  ].includes(engine);
}

/** qualify is a relation's name as the engine's SQL names it: with its schema, but where the schema is filed. */
export function qualify(engine: Engine, schema: string, name: string): string {
  if (filedSchemas(engine)) {
    return quoteIdent(engine, name);
  }
  return `${quoteIdent(engine, schema)}.${quoteIdent(engine, name)}`;
}

/** matchLiteral is text as a SCAN MATCH pattern that matches it alone: Redis's glob characters escaped. */
export function matchLiteral(text: string): string {
  return text.replace(/[*?[\]\\]/g, "\\$&");
}

/**
 * triggerTemplate is a new trigger on a table, as Add trigger starts it: a CREATE TRIGGER of the engine's own
 * shape, which the customer finishes.
 */
export function triggerTemplate(engine: Engine, schema: string, table: string): string {
  const on = qualify(engine, schema, table);
  switch (engine) {
    case Engine.POSTGRESQL:
      return `CREATE TRIGGER new_trigger\n  AFTER INSERT ON ${on}\n  FOR EACH ROW\n  EXECUTE FUNCTION function_name();`;
    case Engine.MYSQL:
    case Engine.MARIADB:
      return `CREATE TRIGGER new_trigger\n  AFTER INSERT ON ${on}\n  FOR EACH ROW\nBEGIN\n  SET @last_id = NEW.id;\nEND`;
    case Engine.SQLITE:
      return `CREATE TRIGGER new_trigger\n  AFTER INSERT ON ${quoteIdent(engine, table)}\nBEGIN\n  SELECT 1;\nEND`;
    case Engine.SQLSERVER:
      return `CREATE TRIGGER ${qualify(engine, schema, "new_trigger")}\n  ON ${on}\n  AFTER INSERT\nAS\nBEGIN\n  SET NOCOUNT ON;\nEND`;
    case Engine.ORACLE:
      return `CREATE OR REPLACE TRIGGER ${qualify(engine, schema, "NEW_TRIGGER")}\n  AFTER INSERT ON ${on}\n  FOR EACH ROW\nBEGIN\n  NULL;\nEND;`;
  }
  return `CREATE TRIGGER new_trigger AFTER INSERT ON ${on}`;
}

const DOCUMENT_NUMBER = /^(NaN|-?Infinity|-?(\d+(\.\d*)?|\.\d+)(e[+-]?\d+)?)$/i;
/** DOCUMENT_KINDS are how the MongoDB console writes a value of each kind that it does not write as its text. */
const DOCUMENT_KINDS: [kinds: RegExp, shown: RegExp, literal: (value: string) => string][] = [
  [/^(int|long|double)$/, DOCUMENT_NUMBER, (v) => v],
  [/^decimal$/, DOCUMENT_NUMBER, (v) => `NumberDecimal(${JSON.stringify(v)})`],
  [/^bool$/, /^(true|false)$/, (v) => v],
  [/^objectId$/, /^[\da-f]{24}$/i, (v) => `ObjectId(${JSON.stringify(v)})`],
  [/^date$/, /^[+-]?\d{4,}-\d\d-\d\dT/, (v) => `ISODate(${JSON.stringify(v)})`],
  [/^uuid$/, /^[\da-f-]{36}$/i, (v) => `UUID(${JSON.stringify(v)})`],
  [/^array$/, /^\[/, (v) => v],
];
const DOCUMENT_TEXT = /^(string|symbol|)$/;

/**
 * documentEqual is what a filter document matches a field's value by: the value as its field's kind is written, and any
 * of them where the field holds several kinds that are shown alike. A kind without a text of its own is Extended JSON.
 */
export function documentEqual(typeName: string, value: string | null): string {
  if (value === null) {
    return "null";
  }
  const literals = typeName.split(" | ").flatMap((kind) => {
    if (DOCUMENT_TEXT.test(kind)) {
      return [JSON.stringify(value)];
    }
    const [, shown, literal] = DOCUMENT_KINDS.find(([kinds]) => kinds.test(kind)) ?? [
      kind,
      /^\{/,
      (v: string) => v,
    ];
    return shown.test(value) ? [literal(value)] : [];
  });
  const [first = JSON.stringify(value), ...others] = new Set(literals);
  return others.length === 0 ? first : `{$in: [${[first, ...others].join(", ")}]}`;
}

/** documentKey is a field's name as a filter document's key: bare where it may be. */
export function documentKey(name: string): string {
  return /^[A-Za-z_][\w]*$/.test(name) ? name : JSON.stringify(name);
}

/**
 * sqlLiteral is a value as a string literal of the engine's SQL, or as its literal of bytes where the value is those:
 * MySQL, MariaDB, and ClickHouse take a backslash as an escape, and so does PostgreSQL with standard_conforming_strings
 * off, which reads E'…' alike either way. SQL Server's Unicode literal is N'…', and it reads a datetime with a space by
 * the login's language, and one with a T alike in all. A TIMESTAMP literal of Oracle's is read whatever the session's
 * formats are.
 */
export function sqlLiteral(engine: Engine, value: string | null, column: TypedColumn = {}): string {
  if (value === null) {
    return "NULL";
  }
  const type = column.dataType?.toLowerCase() ?? "";
  const dated = column.category === TypeCategory.DATETIME;
  const digits = bytesOf(engine, column, value);
  const bytes = digits === undefined ? undefined : bytesLiteral(engine, type, digits);
  if (bytes !== undefined) {
    return bytes;
  }
  let text = value;
  let prefix = "";
  if (backslashes(engine)) {
    // A client may end the statement at a zero byte.
    text = escaped(text).replaceAll("\0", "\\0");
  } else if (postgresFamily(engine) && /[\\\r]/.test(text)) {
    prefix = "E";
    text = escaped(text);
  } else if (engine === Engine.SQLSERVER) {
    prefix = "N";
    if (/^(small)?datetime$/.test(type) || (dated && !LANGUAGELESS.test(type))) {
      text = text.replace(/^(\d{4}-\d\d-\d\d) (\d\d:\d\d:\d\d(\.\d{3})?)$/, "$1T$2");
    }
    // A backslash that ends a line is left out with the line break after it, but for a carriage return alone: each is
    // written twice, and the second left out.
    text = text.replace(/\\(?:(\r?\n)|\r)/g, "\\$&$1");
  } else if (engine === Engine.ORACLE && type.endsWith(" time zone")) {
    prefix = "TIMESTAMP ";
  }
  return `${prefix}'${text.replaceAll("'", "''")}'`;
}

/**
 * escaped writes backslashes twice, and as escapes the line breaks of a text with a carriage return, which an editor
 * that the statement is pasted into leaves out.
 */
function escaped(text: string): string {
  const whole = text.replaceAll("\\", "\\\\");
  return whole.includes("\r") ? whole.replaceAll("\r", "\\r").replaceAll("\n", "\\n") : whole;
}

/**
 * LANGUAGELESS are the types of SQL Server's whose text every language reads alike: all of a time but datetime,
 * smalldatetime, and the types of a database's own that are made from them.
 */
const LANGUAGELESS = /^(date|time|datetime2|datetimeoffset)(\(\d\))?$/;
