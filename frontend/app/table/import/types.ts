import { Engine } from "~/gen/dbselect/v1/connection_pb";
import type { Field } from "./csv";

/** Kind is what a value reads as by its text. zoned is a date and time with its offset. */
type Kind =
  | "integer"
  | "decimal"
  | "double"
  | "boolean"
  | "date"
  | "timestamp"
  | "zoned"
  | "uuid"
  | "json"
  | "text";

/** Values is what one column of a file holds, over every row read. */
export interface Values {
  /** kind is what every value reads as, or undefined while there is none. */
  kind: Kind | undefined;
  /** filled counts the rows that give the column a value. */
  filled: number;
  /** length is the longest value's, in characters. */
  length: number;
  /** whole and scale are the most digits a number has before its point and after it. */
  whole: number;
  scale: number;
  /** wide is an integer past 64 bits. */
  wide: boolean;
  /** firstYear and lastYear bound the dates. */
  firstYear: number;
  lastYear: number;
  /** lettered is a date and time with a T between them. */
  lettered: boolean;
}

export function noValues(): Values {
  return {
    kind: undefined,
    filled: 0,
    length: 0,
    whole: 0,
    scale: 0,
    wide: false,
    firstYear: Infinity,
    lastYear: -Infinity,
    lettered: false,
  };
}

// A number written with a leading zero or a plus is a code, such as a postal code, which a number would not keep.
const NUMBER = /^-?(0|[1-9]\d*)(?:\.(\d+))?([eE][+-]?\d+)?$/;
const BOOLEAN = /^(?:true|false)$/i;
// Past six digits of a second, most databases round.
const DATE =
  /^(\d{4})-(\d\d)-(\d\d)(?:([ T])(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,6})?(Z|[+-]\d\d:\d\d)?)?$/;
const UUID = /^[\da-f]{8}-(?:[\da-f]{4}-){3}[\da-f]{12}$/i;

const MAX_INT64 = 2n ** 63n - 1n;
/** A double gives back a number of this many digits as it was. */
const DOUBLE_DIGITS = 17;

function number(into: Values, text: string): Kind | undefined {
  const found = NUMBER.exec(text);
  if (!found) {
    return undefined;
  }
  const [, whole = "", scale = "", exponent] = found;
  if (exponent !== undefined) {
    return whole.length + scale.length <= DOUBLE_DIGITS ? "double" : "text";
  }
  into.whole = Math.max(into.whole, whole.length);
  into.scale = Math.max(into.scale, scale.length);
  if (scale !== "") {
    return "decimal";
  }
  if (whole.length >= 19) {
    const value = BigInt(text);
    into.wide ||= value > MAX_INT64 || value < -MAX_INT64 - 1n;
  }
  return "integer";
}

function dated(into: Values, text: string): Kind | undefined {
  const found = DATE.exec(text);
  if (!found) {
    return undefined;
  }
  const [year, month, day] = [Number(found[1]), Number(found[2]), Number(found[3])];
  const last = new Date(Date.UTC(2000, month, 0));
  last.setUTCFullYear(year, month, 0);
  if (month < 1 || month > 12 || day < 1 || day > last.getUTCDate()) {
    return undefined;
  }
  into.firstYear = Math.min(into.firstYear, year);
  into.lastYear = Math.max(into.lastYear, year);
  if (found[4] === undefined) {
    return "date";
  }
  into.lettered ||= found[4] === "T";
  return found[5] === undefined ? "timestamp" : "zoned";
}

/** stringKind is what a JSON string reads as: never a number or a boolean, which JSON writes as themselves. */
function stringKind(into: Values, text: string): Kind {
  return dated(into, text) ?? (UUID.test(text) ? "uuid" : "text");
}

function textKind(into: Values, text: string): Kind {
  return number(into, text) ?? (BOOLEAN.test(text) ? "boolean" : stringKind(into, text));
}

/** widened is the kind that holds values of both. */
function widened(a: Kind | undefined, b: Kind): Kind {
  if (a === undefined || a === b) {
    return b;
  }
  const numbers = ["integer", "decimal", "double"];
  const wider = Math.max(numbers.indexOf(a), numbers.indexOf(b));
  return numbers.includes(a) && numbers.includes(b) ? (numbers[wider] as Kind) : "text";
}

/**
 * addValue counts one more value of a column. json is the value as its JSON file holds it, which says whether it
 * is a string, and is left out for a CSV file, whose values are all text.
 */
export function addValue(into: Values, text: Field, json?: { value: unknown }): void {
  if (text === null) {
    return;
  }
  into.filled++;
  into.length = Math.max(into.length, text.length);
  // Nothing turns a column of text back.
  if (into.kind === "text") {
    return;
  }
  let kind: Kind;
  if (!json) {
    kind = textKind(into, text);
  } else if (typeof json.value === "string") {
    kind = stringKind(into, text);
  } else if (typeof json.value === "object" && /^[[{]/.test(text)) {
    kind = "json";
  } else {
    kind = textKind(into, text);
  }
  into.kind = widened(into.kind, kind);
}

/**
 * EngineTypes are the types an engine's new column takes for each kind. A kind left out is text there: the engine
 * has no such type, or does not read one from the text a file writes.
 */
interface EngineTypes {
  integer: string;
  /** decimal is a type that keeps every digit, or undefined past what the engine holds. */
  decimal: (precision: number, scale: number) => string | undefined;
  double: string;
  boolean?: string;
  date?: string;
  timestamp?: string;
  zoned?: string;
  uuid?: string;
  json?: string;
  /** text is the type for the longest value's length. */
  text: (length: number) => string;
  /** lettered is an engine that takes a T between a date and its time. */
  lettered: boolean;
  /** years are the ones its dates reach. */
  years: [number, number];
  /** rowBytes is about what a row's columns of short text may declare in all, where that is bounded. */
  rowBytes?: number;
}

/** SHORT is the length of a column of short text, which can be a key and an index. */
const SHORT = 255;
/** UTF8 is the most bytes a character takes. */
const UTF8 = 4;

/** fitted is a decimal type of a precision and scale, at least 10 digits wide, up to what the engine holds. */
function fitted(name: string, maxPrecision: number, maxScale: number) {
  return (precision: number, scale: number) =>
    precision <= maxPrecision && scale <= maxScale
      ? `${name}(${Math.max(precision, Math.min(10, maxPrecision))},${scale})`
      : undefined;
}

const mysql: EngineTypes = {
  integer: "bigint",
  decimal: fitted("decimal", 65, 30),
  double: "double",
  date: "date",
  timestamp: "datetime(6)",
  json: "json",
  text: (length) => (length <= SHORT ? "varchar(255)" : length <= 16_000 ? "text" : "longtext"),
  lettered: true,
  years: [1000, 9999],
  rowBytes: 60_000,
};

const types: Partial<Record<Engine, EngineTypes>> = {
  [Engine.POSTGRESQL]: {
    integer: "bigint",
    decimal: () => "numeric",
    double: "double precision",
    boolean: "boolean",
    date: "date",
    timestamp: "timestamp",
    zoned: "timestamptz",
    uuid: "uuid",
    json: "jsonb",
    text: () => "text",
    lettered: true,
    years: [1, 9999],
  },
  [Engine.COCKROACHDB]: {
    integer: "INT8",
    decimal: () => "DECIMAL",
    double: "FLOAT8",
    boolean: "BOOL",
    date: "DATE",
    timestamp: "TIMESTAMP",
    zoned: "TIMESTAMPTZ",
    uuid: "UUID",
    json: "JSONB",
    text: () => "STRING",
    lettered: true,
    years: [1, 9999],
  },
  [Engine.MYSQL]: mysql,
  [Engine.MARIADB]: mysql,
  [Engine.SQLITE]: {
    integer: "INTEGER",
    // SQLite keeps a decimal as a double, whose first 15 digits it holds to.
    decimal: (precision) => (precision <= 15 ? "NUMERIC" : undefined),
    double: "REAL",
    text: () => "TEXT",
    lettered: true,
    years: [1, 9999],
  },
  [Engine.SQLSERVER]: {
    integer: "bigint",
    decimal: fitted("decimal", 38, 38),
    double: "float",
    boolean: "bit",
    date: "date",
    timestamp: "datetime2",
    zoned: "datetimeoffset",
    uuid: "uniqueidentifier",
    text: (length) => (length <= SHORT ? "nvarchar(255)" : "nvarchar(max)"),
    lettered: true,
    years: [1, 9999],
  },
  [Engine.ORACLE]: {
    integer: "NUMBER(19)",
    decimal: fitted("NUMBER", 38, 38),
    double: "BINARY_DOUBLE",
    date: "DATE",
    timestamp: "TIMESTAMP",
    text: (length) => (length <= SHORT ? "VARCHAR2(255 CHAR)" : "CLOB"),
    lettered: false,
    years: [1, 9999],
  },
  [Engine.CLICKHOUSE]: {
    integer: "Int64",
    decimal: fitted("Decimal", 76, 76),
    double: "Float64",
    boolean: "Bool",
    date: "Date32",
    timestamp: "DateTime64(6)",
    uuid: "UUID",
    text: () => "String",
    lettered: true,
    // ClickHouse stores a date outside of these as the nearest one, and says nothing.
    years: [1900, 2299],
  },
  [Engine.FIREBIRD]: {
    integer: "BIGINT",
    decimal: fitted("NUMERIC", 18, 18),
    double: "DOUBLE PRECISION",
    boolean: "BOOLEAN",
    date: "DATE",
    timestamp: "TIMESTAMP",
    text: (length) => (length <= SHORT ? "VARCHAR(255)" : "BLOB SUB_TYPE TEXT"),
    lettered: false,
    years: [1, 9999],
    rowBytes: 60_000,
  },
};

/** typesColumns is an engine whose new table takes its columns' types from a file. */
export function typesColumns(engine: Engine): boolean {
  return types[engine] !== undefined;
}

function typeOf(t: EngineTypes, v: Values, blanks: boolean): string | undefined {
  const dates = v.firstYear >= t.years[0] && v.lastYear <= t.years[1];
  switch (blanks ? "text" : v.kind) {
    case "integer":
      return v.wide ? t.decimal(v.whole, 0) : t.integer;
    case "decimal":
      return t.decimal(v.whole + v.scale, v.scale);
    case "double":
      return t.double;
    case "boolean":
      return t.boolean;
    case "date":
      return dates ? t.date : undefined;
    case "timestamp":
      return dates && (t.lettered || !v.lettered) ? t.timestamp : undefined;
    case "zoned":
      return dates && (t.lettered || !v.lettered) ? t.zoned : undefined;
    case "uuid":
      return t.uuid;
    case "json":
      return t.json;
  }
  return undefined;
}

/**
 * columnTypes are the types of a new table's columns that hold a file's columns, one for each. rows is how many
 * rows the file has, and emptyIsNull says that a field without a value is NULL: where it is an empty string
 * instead, a column with one is text.
 */
export function columnTypes(
  engine: Engine,
  columns: readonly Values[],
  rows: number,
  emptyIsNull: boolean,
): string[] {
  const t = types[engine];
  if (!t) {
    return columns.map(() => "");
  }
  const found = columns.map((v) => typeOf(t, v, !emptyIsNull && v.filled < rows));
  const texts = found.filter((type) => type === undefined).length;
  // A row of many short columns can pass what a table may declare: long text is kept outside of the row.
  const crowded = t.rowBytes !== undefined && texts * SHORT * UTF8 > t.rowBytes;
  return found.map(
    (type, i) =>
      type ?? t.text(crowded ? Math.max(columns[i]!.length, SHORT + 1) : columns[i]!.length),
  );
}
