import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { reserved } from "./reserved";

function mysqlFamily(engine: Engine): boolean {
  return engine === Engine.MYSQL || engine === Engine.MARIADB;
}

/** backslashes is an engine whose strings take a backslash as an escape. */
function backslashes(engine: Engine): boolean {
  return mysqlFamily(engine) || engine === Engine.CLICKHOUSE;
}

/**
 * quoteIdent quotes a name as the engine's SQL does: in backticks on MySQL, MariaDB, and ClickHouse, brackets on
 * SQL Server, double quotes elsewhere.
 */
export function quoteIdent(engine: Engine, name: string): string {
  if (engine === Engine.SQLSERVER) {
    return `[${name.replaceAll("]", "]]")}]`;
  }
  if (engine === Engine.CLICKHOUSE) {
    return `\`${name.replaceAll("\\", "\\\\").replaceAll("`", "\\`")}\``;
  }
  const q = mysqlFamily(engine) ? "`" : '"';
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
 * Firebird 5's PUBLIC and SYSTEM, DynamoDB's region, and the main of data files and of an Access database.
 */
export function filedSchemas(engine: Engine): boolean {
  return [Engine.FIREBIRD, Engine.DYNAMODB, Engine.FILES, Engine.ACCESS].includes(engine);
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

/**
 * documentLiteral is a value as the MongoDB console writes it, by its field's type: a number, a boolean, an
 * ObjectId, a date, a UUID, or Extended JSON as itself, and anything else as a string.
 */
export function documentLiteral(typeName: string, value: string | null): string {
  if (value === null) {
    return "null";
  }
  switch (typeName.split(" | ")[0]) {
    case "int":
    case "long":
    case "double":
      return /^-?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$/.test(value) ? value : JSON.stringify(value);
    case "decimal":
      return `NumberDecimal(${JSON.stringify(value)})`;
    case "bool":
      return value === "true" || value === "false" ? value : JSON.stringify(value);
    case "objectId":
      return `ObjectId(${JSON.stringify(value)})`;
    case "date":
      return `ISODate(${JSON.stringify(value)})`;
    case "uuid":
      return `UUID(${JSON.stringify(value)})`;
    case "object":
    case "array":
      return value;
  }
  return JSON.stringify(value);
}

/** documentKey is a field's name as a filter document's key: bare where it may be. */
export function documentKey(name: string): string {
  return /^[A-Za-z_][\w]*$/.test(name) ? name : JSON.stringify(name);
}

/**
 * sqlLiteral is a value as a string literal of the engine's SQL: MySQL, MariaDB, and ClickHouse take a backslash
 * as an escape, and SQL Server's Unicode literal is N'…'. type is the column's: SQL Server reads a datetime with a
 * space by the login's language, and one with a T alike in all, and a TIMESTAMP literal of Oracle's is read whatever the
 * session's formats are.
 */
export function sqlLiteral(engine: Engine, value: string | null, type = ""): string {
  if (value === null) {
    return "NULL";
  }
  let text = backslashes(engine) ? value.replaceAll("\\", "\\\\") : value;
  let prefix = "";
  if (engine === Engine.SQLSERVER) {
    prefix = "N";
    if (/^(small)?datetime$/i.test(type)) {
      text = text.replace(/^(\d{4}-\d\d-\d\d) (\d\d:\d\d:\d\d(\.\d{3})?)$/, "$1T$2");
    }
  } else if (engine === Engine.ORACLE && / time zone$/i.test(type)) {
    prefix = "TIMESTAMP ";
  }
  return `${prefix}'${text.replaceAll("'", "''")}'`;
}
