import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { ParquetKind, type ParquetColumn } from "~/gen/dbselect/v1/dbselect_service_pb";

/** NewType is the type a new table's column takes for a file's, and what the column does not keep. */
export interface NewType {
  dataType: string;
  /** zoneDropped names the type that keeps no zone, where the file's values have one. */
  zoneDropped?: string;
}

/** Timed is a type of a date and a time: the digits of a second it keeps, and the years it holds. */
interface Timed {
  type: string;
  digits: number;
  years?: [number, number];
}

/**
 * ParquetTypes are the types an engine's new column takes for each of a Parquet file's, each holding every value. One
 * left out is text there.
 */
interface ParquetTypes {
  int32: string;
  int64: string;
  /** decimal is a type of exactly these digits, or undefined past what the engine holds. */
  decimal: (precision: number, scale: number) => string | undefined;
  double: string;
  /** finite is an engine whose double holds no NaN and no infinity. */
  finite?: boolean;
  boolean: string;
  date?: string;
  /** time, timestamp, and zoned are from the fewest digits to the most. */
  time?: Timed[];
  timestamp?: Timed[];
  zoned?: Timed[];
  uuid?: string;
  json?: string;
  bytes: string;
  text: (length: number) => string;
  years: [number, number];
  /** rowBytes is about what a row's columns of short text may declare in all, where that is bounded. */
  rowBytes?: number;
}

/** SHORT is the length of a column of short text, which can be a key and an index. */
const SHORT = 255;
/** UTF8 is the most bytes a character takes. */
const UTF8 = 4;

function decimal(name: string, most: number, mostScale = most) {
  return (precision: number, scale: number) =>
    precision <= most && scale <= mostScale ? `${name}(${precision},${scale})` : undefined;
}

const mysql: ParquetTypes = {
  int32: "int",
  int64: "bigint",
  decimal: decimal("decimal", 65, 30),
  double: "double",
  finite: true,
  boolean: "tinyint(1)",
  date: "date",
  time: [{ type: "time(6)", digits: 6 }],
  timestamp: [{ type: "datetime(6)", digits: 6 }],
  uuid: "char(36)",
  json: "json",
  bytes: "longblob",
  text: (length) => (length <= SHORT ? "varchar(255)" : length <= 16_000 ? "text" : "longtext"),
  years: [1000, 9999],
  rowBytes: 60_000,
};

const types: Partial<Record<Engine, ParquetTypes>> = {
  [Engine.POSTGRESQL]: {
    int32: "integer",
    int64: "bigint",
    decimal: decimal("numeric", 1000),
    double: "double precision",
    boolean: "boolean",
    date: "date",
    time: [{ type: "time", digits: 6 }],
    timestamp: [{ type: "timestamp", digits: 6 }],
    zoned: [{ type: "timestamptz", digits: 6 }],
    uuid: "uuid",
    json: "jsonb",
    bytes: "bytea",
    text: () => "text",
    years: [1, 9999],
  },
  [Engine.COCKROACHDB]: {
    int32: "INT4",
    int64: "INT8",
    decimal: decimal("DECIMAL", 1000),
    double: "FLOAT8",
    boolean: "BOOL",
    date: "DATE",
    time: [{ type: "TIME", digits: 6 }],
    timestamp: [{ type: "TIMESTAMP", digits: 6 }],
    zoned: [{ type: "TIMESTAMPTZ", digits: 6 }],
    uuid: "UUID",
    json: "JSONB",
    bytes: "BYTES",
    text: () => "STRING",
    years: [1, 9999],
  },
  [Engine.MYSQL]: mysql,
  [Engine.MARIADB]: mysql,
  [Engine.SQLITE]: {
    int32: "INTEGER",
    int64: "INTEGER",
    // SQLite keeps a decimal as a double, whose first 15 digits it holds to.
    decimal: (precision) => (precision <= 15 ? "NUMERIC" : undefined),
    double: "REAL",
    boolean: "BOOLEAN",
    bytes: "BLOB",
    text: () => "TEXT",
    years: [1, 9999],
  },
  [Engine.SQLSERVER]: {
    int32: "int",
    int64: "bigint",
    decimal: decimal("decimal", 38),
    double: "float",
    finite: true,
    boolean: "bit",
    date: "date",
    time: [{ type: "time", digits: 7 }],
    timestamp: [{ type: "datetime2", digits: 7 }],
    zoned: [{ type: "datetimeoffset", digits: 7 }],
    uuid: "uniqueidentifier",
    bytes: "varbinary(max)",
    text: (length) => (length <= SHORT ? "nvarchar(255)" : "nvarchar(max)"),
    years: [1, 9999],
  },
  [Engine.ORACLE]: {
    int32: "NUMBER(10)",
    int64: "NUMBER(19)",
    decimal: decimal("NUMBER", 38),
    double: "BINARY_DOUBLE",
    boolean: "NUMBER(1)",
    date: "DATE",
    timestamp: [
      { type: "TIMESTAMP", digits: 6 },
      { type: "TIMESTAMP(9)", digits: 9 },
    ],
    zoned: [
      { type: "TIMESTAMP WITH TIME ZONE", digits: 6 },
      { type: "TIMESTAMP(9) WITH TIME ZONE", digits: 9 },
    ],
    bytes: "BLOB",
    text: (length) => (length <= SHORT ? "VARCHAR2(255 CHAR)" : "CLOB"),
    years: [1, 9999],
  },
  [Engine.CLICKHOUSE]: {
    int32: "Int32",
    int64: "Int64",
    decimal: decimal("Decimal", 76),
    double: "Float64",
    boolean: "Bool",
    date: "Date32",
    // ClickHouse stores a date outside of these years as the nearest one, and says nothing.
    timestamp: [
      { type: "DateTime64(6)", digits: 6 },
      { type: "DateTime64(9)", digits: 9, years: [1900, 2261] },
    ],
    zoned: [
      { type: "DateTime64(6, 'UTC')", digits: 6 },
      { type: "DateTime64(9, 'UTC')", digits: 9, years: [1900, 2261] },
    ],
    uuid: "UUID",
    bytes: "String",
    text: () => "String",
    years: [1900, 2299],
  },
  [Engine.FIREBIRD]: {
    int32: "INTEGER",
    int64: "BIGINT",
    decimal: decimal("NUMERIC", 18),
    double: "DOUBLE PRECISION",
    finite: true,
    boolean: "BOOLEAN",
    date: "DATE",
    time: [{ type: "TIME", digits: 4 }],
    timestamp: [{ type: "TIMESTAMP", digits: 4 }],
    bytes: "BLOB SUB_TYPE BINARY",
    text: (length) => (length <= SHORT ? "VARCHAR(255)" : "BLOB SUB_TYPE TEXT"),
    years: [1, 9999],
    rowBytes: 60_000,
  },
};

function typeOf(t: ParquetTypes, c: ParquetColumn): NewType | undefined {
  const of = (dataType: string | undefined) => (dataType === undefined ? undefined : { dataType });
  const m = c.measures;
  const empty = !m || m.filled === 0n;
  const holds = ([first, last]: [number, number]) =>
    empty || (m.firstYear >= first && m.lastYear <= last);
  const timed = (choices: Timed[] | undefined) =>
    choices?.find((one) => (m?.fraction ?? 0) <= one.digits && holds(one.years ?? t.years))?.type;
  switch (c.kind) {
    case ParquetKind.INTEGER:
      if (m?.wide) {
        return of(t.decimal(20, 0));
      }
      return of(c.bits === 32 && !c.unsigned ? t.int32 : t.int64);
    case ParquetKind.DECIMAL:
      return of(t.decimal(c.precision, c.scale));
    case ParquetKind.DOUBLE:
      return t.finite && m?.notFinite ? undefined : of(t.double);
    case ParquetKind.BOOLEAN:
      return of(t.boolean);
    case ParquetKind.DATE:
      return holds(t.years) ? of(t.date) : undefined;
    case ParquetKind.TIME:
      return of(t.time?.find((one) => (m?.fraction ?? 0) <= one.digits)?.type);
    case ParquetKind.TIMESTAMP:
      return of(timed(t.timestamp));
    case ParquetKind.INSTANT: {
      const plain = t.zoned ? undefined : timed(t.timestamp);
      return plain === undefined ? of(timed(t.zoned)) : { dataType: plain, zoneDropped: plain };
    }
    case ParquetKind.UUID:
      return of(t.uuid);
    case ParquetKind.JSON:
      return of(t.json);
    case ParquetKind.BYTES:
      return of(t.bytes);
  }
  return undefined;
}

/** parquetTypes are the types of a new table's columns that hold a Parquet file's, one for each. */
export function parquetTypes(engine: Engine, columns: readonly ParquetColumn[]): NewType[] {
  const t = types[engine];
  if (!t) {
    return columns.map(() => ({ dataType: "" }));
  }
  const found = columns.map((c) => typeOf(t, c));
  const texts = found.filter((type) => type === undefined).length;
  // A row of many short columns can pass what a table may declare: long text is kept outside of the row.
  const crowded = t.rowBytes !== undefined && texts * SHORT * UTF8 > t.rowBytes;
  return found.map((type, i) => {
    const length = Number(columns[i]!.measures?.length ?? 0n);
    return type ?? { dataType: t.text(crowded ? Math.max(length, SHORT + 1) : length) };
  });
}
