import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { bytesOf, pieces, type TypedColumn } from "~/lib/sql-bytes";
import { bareIdent, quoteIdent, sqlLiteral } from "~/lib/syntax";

/**
 * NamedColumn is what of a column a condition on it follows: an enum's labels tell it from a domain over one, and a
 * search field's comment names the other ways it is indexed. equalSchema is the schema of its type's =, where a bare =
 * may be another login's.
 */
export type NamedColumn = TypedColumn & {
  name: string;
  enumLabels?: string[];
  comment?: string;
  equalSchema?: string;
};

/** LONGEST is the longest value a condition is made of: ClickHouse reads 256 KB of a statement, DynamoDB 8,192 characters. */
const LONGEST = 50_000;
const DYNAMO_LONGEST = 8_000;

/**
 * equalTo is a condition that finds the rows whose column holds the value a cell shows: = and its literal, or what the
 * engine has for a type without an = of its own, or whose = misses the value. It is undefined where there is none.
 */
export function equalTo(engine: Engine, column: NamedColumn, value: string): string | undefined {
  if (value.length > (engine === Engine.DYNAMODB ? DYNAMO_LONGEST : LONGEST)) {
    return undefined;
  }
  const name = quoteIdent(engine, column.name);
  const plain = `${name} = ${sqlLiteral(engine, value, column)}`;
  const type = (column.dataType ?? "").toLowerCase();
  const shown = `'${value.replaceAll("'", "''")}'`;
  switch (engine) {
    case Engine.MYSQL:
    case Engine.MARIADB:
      return mysqlEqual(name, type, value, sqlLiteral(engine, value), plain);
    case Engine.SQLITE:
      return sqliteEqual(name, type, value, plain);
    case Engine.FILES:
      // A file's true is the number 1 where its column is of true and false.
      return column.category === TypeCategory.BOOL && /^(t|f|true|false)$/.test(value)
        ? `${name} = ${value.startsWith("t") ? "TRUE" : "FALSE"}`
        : plain;
    case Engine.DYNAMODB:
      return dynamoEqual(name, column.dataType ?? "", value);
    case Engine.ELASTICSEARCH:
    case Engine.OPENSEARCH:
      return searchEqual(engine, name, type, column, value, plain);
    case Engine.CLICKHOUSE:
      if (/^(nullable\()?(b?float)/.test(type) && /^nan$/i.test(value)) {
        return `isNaN(${name})`;
      }
      if (type.startsWith("aggregatefunction")) {
        return `hex(${name}) = '${value.slice(2).toUpperCase()}'`;
      }
      return /^(nullable\()?(json|variant|dynamic|interval)/.test(type)
        ? `toString(${name}) = ${sqlLiteral(engine, value)}`
        : plain;
    case Engine.TRINO:
      return trinoEqual(name, type, value, shown, plain);
    case Engine.FIREBIRD:
      return firebirdEqual(name, type, column, value, shown, plain);
    case Engine.POSTGRESQL:
    case Engine.COCKROACHDB:
      return postgresEqual(engine, name, column, value);
    case Engine.SQLSERVER:
      return sqlServerEqual(name, type, column, value, plain);
    case Engine.ORACLE:
      return oracleEqual(name, column, value, plain);
  }
  return plain;
}

/**
 * mysqlEqual compares a FLOAT as one, since 0.1 is a DOUBLE there and equals none, a JSON, which takes text for a
 * string, by its own text, and so a date with a zero in it, which a strict session refuses to read.
 */
function mysqlEqual(
  name: string,
  type: string,
  value: string,
  literal: string,
  plain: string,
): string {
  if (type.startsWith("float")) {
    return `${name} = CAST(${literal} AS FLOAT)`;
  }
  if (type === "json") {
    return `CAST(${name} AS CHAR) COLLATE utf8mb4_bin = ${literal}`;
  }
  return /^(date|timestamp)/.test(type) && /^\d{4}-(00-\d\d|\d\d-00)/.test(value)
    ? `CAST(${name} AS CHAR) = ${literal}`
    : plain;
}

/** SQLITE_NUMBER is a number as SQLite prints it. */
const SQLITE_NUMBER = /^-?(0|[1-9]\d*)(\.\d+(e[+-]\d+)?)?$/;

/**
 * sqliteEqual names a number beside its text where a column's type does not make one of the other, as in a column
 * without a type: 5 and '5' are shown alike, and equal nothing but themselves. SQLite prints an infinity as Inf, and
 * reads that as text in every column.
 */
function sqliteEqual(name: string, type: string, value: string, plain: string): string {
  const text = /char|clob|text/.test(type) && !type.includes("int");
  if (/^-?Inf$/.test(value) && !text) {
    return `${name} IN (${value.startsWith("-") ? "-" : ""}9e999, '${value}')`;
  }
  const converts = !/^$|^any$|blob/.test(type) || type.includes("int") || text;
  return converts || !SQLITE_NUMBER.test(value) ? plain : `${name} IN (${value}, '${value}')`;
}

/**
 * dynamoEqual writes a value as each kind that a column holds writes it in PartiQL: nothing equals a value of another
 * kind. Its bytes have no literal.
 */
function dynamoEqual(name: string, kinds: string, value: string): string | undefined {
  const quoted = (text: string) => `'${text.replaceAll("'", "''")}'`;
  const literals = kinds.split(" | ").flatMap((kind) => {
    switch (kind) {
      case "N":
        return /^[-+]?[\d.]+(e[-+]?\d+)?$/i.test(value) ? [value] : [];
      case "BOOL":
        return /^(true|false)$/.test(value) ? [value] : [];
      case "M":
      case "L":
      case "SS":
      case "NS": {
        if (!/^[[{]/.test(value)) {
          return [];
        }
        // JSON is PartiQL but for its strings' quotes, and a set's brackets.
        const text = value.replace(/"(?:[^"\\]|\\.)*"/g, (s) => quoted(JSON.parse(s) as string));
        return [kind.endsWith("S") ? `<<${text.slice(1, -1)}>>` : text];
      }
      case "S":
      case "":
        return [quoted(value)];
    }
    return [];
  });
  if (literals.length < 2) {
    return literals[0] === undefined ? undefined : `${name} = ${literals[0]}`;
  }
  return `${name} IN [${literals.join(", ")}]`;
}

/** KEYWORD_LIMIT is the longest text that a text field's own keyword holds, as a field is mapped by itself. */
const KEYWORD_LIMIT = 256;

/**
 * searchEqual compares a text field, which is kept as its words, by its keyword where = reads one, and by the phrase
 * elsewhere. Nothing compares a place, a shape, an object, bytes, or a field of several values by them all.
 */
function searchEqual(
  engine: Engine,
  name: string,
  type: string,
  column: NamedColumn,
  value: string,
  plain: string,
): string | undefined {
  if (
    /^((geo_)?(point|shape)|binary)$/.test(type) ||
    column.category === TypeCategory.JSON ||
    listed(value)
  ) {
    return undefined;
  }
  const open = engine === Engine.OPENSEARCH;
  const literal = sqlLiteral(engine, value);
  if (type === "text") {
    // OpenSearch reads a keyword by that name alone.
    const keyword = open ? /\bkeyword \(keyword\)/ : /\(keyword\)/;
    if (keyword.test(column.comment ?? "") && value.length <= KEYWORD_LIMIT) {
      return plain;
    }
    if (!/[\p{L}\p{N}]/u.test(value)) {
      return undefined;
    }
    return open
      ? `MATCH_PHRASE(${name}, ${literal})`
      : `MATCH(${sqlLiteral(engine, column.name)}, ${literal}, 'type=phrase')`;
  }
  if (open && column.category === TypeCategory.NUMBER) {
    return `${name} = ${value}`;
  }
  return open && type.startsWith("date") ? `${name} = TIMESTAMP(${literal})` : plain;
}

/** listed reports a field's several values, which are shown as JSON's list. */
function listed(value: string): boolean {
  try {
    return value.startsWith("[") && Array.isArray(JSON.parse(value));
  } catch {
    return false;
  }
}

/** FIREBIRD_LITERAL is how many characters of text a literal of Firebird's is given, which holds 16,383. */
const FIREBIRD_LITERAL = 16_000;

/**
 * firebirdEqual reads a FLOAT's digits as a FLOAT, where = reads them as a DOUBLE PRECISION, and compares a NaN, which
 * = refuses, by its text.
 */
function firebirdEqual(
  name: string,
  type: string,
  column: TypedColumn,
  value: string,
  shown: string,
  plain: string,
): string {
  if (type === "float") {
    return `${name} = CAST(${shown} AS FLOAT)`;
  }
  if (type.startsWith("decfloat") && /nan$/i.test(value)) {
    return `CAST(${name} AS VARCHAR(42)) = ${shown}`;
  }
  return type.startsWith("blob") && bytesOf(Engine.FIREBIRD, column, value) === undefined
    ? `${name} = ${joined(
        textPieces(value, FIREBIRD_LITERAL, () => 1),
        (first) => `CAST(${first} AS BLOB SUB_TYPE TEXT CHARACTER SET UTF8)`,
      )}`
    : plain;
}

/** TRINO_TYPED are the types of Trino's whose literal is their name ahead of a text. */
const TRINO_TYPED =
  /^(boolean|bigint|decimal|real|double|date|uuid|ipaddress|json|time|timestamp)(?=\(|$)/;

/** trinoEqual writes a value as its type's own literal: Trino compares text with nothing else. */
function trinoEqual(
  name: string,
  type: string,
  value: string,
  shown: string,
  plain: string,
): string | undefined {
  if (/^(varchar|varbinary)\b/.test(type)) {
    return plain;
  }
  if (type.startsWith("char(")) {
    // A char is shown to its length with spaces, without which it is compared.
    return `${name} = '${value.replace(/ +$/, "").replaceAll("'", "''")}'`;
  }
  // The least bigint is no number with a sign, and a decimal of more digits than a bigint's is none without a point.
  if (/^(tinyint|smallint|integer|bigint|decimal)\b/.test(type) && value.length < 19) {
    return `${name} = ${value}`;
  }
  if (value === "NaN" && /^(real|double)$/.test(type)) {
    return `is_nan(${name})`;
  }
  const typed = TRINO_TYPED.exec(type);
  if (typed) {
    return `${name} = ${typed[0].toUpperCase()} ${shown}`;
  }
  if (type.startsWith("interval ")) {
    return `${name} = INTERVAL ${shown} ${type.includes("day") ? "DAY TO SECOND" : "YEAR TO MONTH"}`;
  }
  if (/^(hyperloglog|p4hyperloglog|qdigest|tdigest|setdigest)\b/.test(type)) {
    return `CAST(${name} AS varbinary) = X'${value.slice(2)}'`;
  }
  return trinoJSON(type) ? `CAST(${name} AS json) = JSON ${shown}` : undefined;
}

/** trinoJSON reports an array, a map, or a row that Trino casts to the JSON shown: of no bytes, and named fields. */
function trinoJSON(type: string): boolean {
  const named = type.replace(/"(?:[^"]|"")*"/g, "@");
  return (
    /^(array|map|row)\(/.test(named) &&
    !/row\((?!@)/.test(named) &&
    !/\b(varbinary|uuid|ipaddress|interval|time(?!stamp))\b/.test(named)
  );
}

/**
 * POSTGRES_EQUAL are the types, of those that a category does not tell of, whose = finds the value shown, and a list's
 * where each of its values has one. The last are extensions', in any schema. Two boxes are equal by their areas, and a
 * json, an xml, and a point have no =. A type of its owner's may hold one of those.
 */
const POSTGRES_EQUAL =
  /^(bigint|integer|smallint|numeric|real|double precision|money|oid|text|character|character varying|name|boolean|date|interval|uuid|bytea|jsonb|inet|cidr|macaddr|macaddr8|bit|bit varying|tsvector|tsquery|pg_lsn|xid|xid8|(time|timestamp) with(out)? time zone|(int4|int8|num|ts|tstz|date)(multi)?range|(\w+\.)?(citext|hstore|ltree|geometry|geography|vector|halfvec|sparsevec))$/;

/** POSTGRES_NAMED are the types that show an oid as the name of what has it. */
const POSTGRES_NAMED =
  /^reg(class|collation|config|database|dictionary|namespace|oper|operator|proc|procedure|role|type)$/;

/**
 * postgresEqual compares a column by its type's own =, and one whose = misses the value by its text. It names the
 * schema of each name in the condition where another login's could be taken for it, and only there, for who reads it.
 */
function postgresEqual(engine: Engine, name: string, column: NamedColumn, value: string): string {
  const literal = sqlLiteral(engine, value, column);
  const { dataType = "", equalSchema } = column;
  // A built-in type is shown with its schema where the login's search_path finds another of its name first.
  const type = dataType.replace(/^pg_catalog\./, "");
  const equal = (schema: string) =>
    equalSchema ? `OPERATOR(${bareIdent(engine, schema)}.=)` : "=";
  const cast = (to: string) => (equalSchema ? `::pg_catalog.${to}` : `::${to}`);
  // An oid is compared with text that is a number, and the name shown is its type's own.
  if (POSTGRES_NAMED.test(type)) {
    return `${name} ${equal("pg_catalog")} ${literal}${cast(type)}`;
  }
  return postgresFinds({ ...column, dataType: type })
    ? `${name} ${equal(equalSchema ?? "")} ${literal}`
    : `${name}${cast("text")} ${equal("pg_catalog")} ${sqlLiteral(engine, value)}`;
}

/** postgresFinds reports a column whose = finds the value shown. */
function postgresFinds({ dataType = "", category, enumLabels = [] }: NamedColumn): boolean {
  switch (category) {
    case TypeCategory.ENUM:
      return enumLabels.length > 0;
    case TypeCategory.JSON:
    case TypeCategory.ARRAY:
    case TypeCategory.OTHER:
      return POSTGRES_EQUAL.test(dataType.replace(/\([^)]*\)/, "").replace(/(\[\d*\])+$/, ""));
  }
  return true;
}

/** sqlServerEqual compares a type without an = as what it converts to, and a sql_variant with each type shown so. */
function sqlServerEqual(
  name: string,
  type: string,
  column: TypedColumn,
  value: string,
  plain: string,
): string {
  const literal = sqlLiteral(Engine.SQLSERVER, value);
  const digits = bytesOf(Engine.SQLSERVER, column, value);
  if (/^(text|ntext|xml|json|vector)\b/.test(type)) {
    return `CAST(${name} AS NVARCHAR(MAX)) = ${literal}`;
  }
  if (digits !== undefined && /^(image|geometry|geography)$/.test(type)) {
    return `CAST(${name} AS VARBINARY(MAX)) = 0x${digits}`;
  }
  if (type !== "sql_variant") {
    return plain;
  }
  const as: string[] = [];
  if (digits !== undefined) {
    as.push(`0x${digits}`);
  } else if (/^-?\d+(\.\d+)?(e[-+]?\d+)?$/i.test(value)) {
    // A number too long for a DECIMAL is none of its digits, and 5 as an INT is not 5 as a FLOAT.
    const exact = !/e/i.test(value) && value.replace(/\D/g, "").length <= 38;
    as.push(
      ...(exact ? [value, `${value}E0`] : [`TRY_CAST(${literal} AS FLOAT)`]),
      `TRY_CAST(${literal} AS REAL)`,
    );
  } else if (/^\d{4}-\d\d-\d\d/.test(value)) {
    const moment = literal.replace(/^(N'.{10}) /, "$1T");
    as.push(`TRY_CAST(${literal} AS DATETIMEOFFSET)`, `TRY_CAST(${moment} AS DATETIME)`);
  } else if (/^\d\d:\d\d:\d\d/.test(value)) {
    as.push(`TRY_CAST(${literal} AS TIME)`);
  } else if (/^[\da-f]{8}(-[\da-f]{4}){3}-[\da-f]{12}$/i.test(value)) {
    as.push(`CAST(${literal} AS UNIQUEIDENTIFIER)`);
  }
  return as.length === 0 ? plain : `${name} IN (${[literal, ...as].join(", ")})`;
}

/** ORACLE_LITERAL is the most bytes of text that a literal of Oracle's SQL holds, and ORACLE_RAW of bytes. */
const ORACLE_LITERAL = 4000;
const ORACLE_RAW = 2000;

function oracleEqual(
  name: string,
  column: TypedColumn,
  value: string,
  plain: string,
): string | undefined {
  const [, declared = "", inside] = /^([^(]*)(?:\((.*)\))?/.exec(column.dataType ?? "") ?? [];
  const type = declared.toUpperCase();
  // A package is looked for in the login's current schema before it is in the public synonyms.
  const compared = (expr: string, text: string) => `SYS.DBMS_LOB.COMPARE(${expr}, ${text}) = 0`;
  switch (type) {
    case "CLOB":
    case "XMLTYPE":
      return compared(
        type === "CLOB" ? name : `XMLSERIALIZE(CONTENT ${name} AS CLOB)`,
        oracleText(value, "TO_CLOB"),
      );
    case "NCLOB":
      return compared(name, oracleText(value, "TO_NCLOB"));
    case "JSON":
      return `JSON_EQUAL(${name}, JSON(${oracleText(value, "TO_CLOB")}))`;
    case "VECTOR": {
      const vector = `TO_VECTOR(${oracleText(value, "TO_CLOB")}${inside ? `, ${inside}` : ""})`;
      return compared(
        `FROM_VECTOR(${name} RETURNING CLOB)`,
        `FROM_VECTOR(${vector} RETURNING CLOB)`,
      );
    }
    case "NCHAR":
    case "NVARCHAR2":
      return `${name} = ${oracleText(value, "TO_NCHAR")}`;
    case "BLOB": {
      const digits = bytesOf(Engine.ORACLE, column, value) ?? "";
      const cut = pieces(digits, ORACLE_RAW);
      return cut.length === 1
        ? compared(name, `HEXTORAW('${digits}')`)
        : [
            `SYS.DBMS_LOB.GETLENGTH(${name}) = ${digits.length / 2}`,
            ...cut.map(
              (piece, i) =>
                `SYS.DBMS_LOB.SUBSTR(${name}, ${ORACLE_RAW}, ${i * ORACLE_RAW + 1}) = HEXTORAW('${piece}')`,
            ),
          ].join(" AND ");
    }
    case "LONG":
    case "LONG RAW":
    case "BFILE":
      return undefined;
    case "DATE":
    case "TIMESTAMP":
      return value.startsWith("-")
        ? `${name} = TO_TIMESTAMP('${value}', 'SYYYY-MM-DD HH24:MI:SSXFF')`
        : plain;
  }
  // What is left without a category is a type of its owner's, whose text Oracle does not read.
  return column.category === TypeCategory.OTHER && !type.startsWith("INTERVAL ")
    ? undefined
    : plain;
}

/** oracleText is a text as one literal, or as those that hold it in turn, the first made a type that holds more by to. */
function oracleText(value: string, to: string): string {
  const encoder = new TextEncoder();
  return joined(
    textPieces(value, ORACLE_LITERAL, (char) => encoder.encode(char).length),
    (first) => `${to}(${first})`,
  );
}

/** joined is a text's pieces as literals, the first of several made a type that holds them all by grown. */
function joined(pieces: string[], grown: (first: string) => string): string {
  const [first = "", ...rest] = pieces.map((piece) => `'${piece.replaceAll("'", "''")}'`);
  return rest.length === 0 ? first : [grown(first), ...rest].join(" || ");
}

/** textPieces cuts a text into those of at most n each, as size counts a character. */
function textPieces(value: string, n: number, size: (char: string) => number): string[] {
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
