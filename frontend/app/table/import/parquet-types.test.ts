import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import {
  ParquetColumnSchema,
  ParquetKind,
  ParquetRefusalReason,
  ParquetRefusalSchema,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import { parquetTypes } from "./parquet-types";
import { foundIn, refusedAfter, textNote } from "./parquet-view";

type Column = MessageInitShape<typeof ParquetColumnSchema>;

const column = (init: Column) => create(ParquetColumnSchema, init);
const years = { filled: 1n, firstYear: 2026, lastYear: 2026 };
const typeOf = (engine: Engine, init: Column) => parquetTypes(engine, [column(init)])[0];

describe("a Parquet column's type", () => {
  const { POSTGRESQL, MYSQL, SQLITE, SQLSERVER, ORACLE, FIREBIRD, CLICKHOUSE } = Engine;
  const cases: Record<string, { column: Column; want: [Engine, string][] }> = {
    "an integer of 32 bits": {
      column: { kind: ParquetKind.INTEGER, bits: 32 },
      want: [
        [POSTGRESQL, "integer"],
        [ORACLE, "NUMBER(10)"],
      ],
    },
    "an unsigned integer of 32 bits": {
      column: { kind: ParquetKind.INTEGER, bits: 32, unsigned: true },
      want: [[POSTGRESQL, "bigint"]],
    },
    "an unsigned integer past 63 bits": {
      column: { kind: ParquetKind.INTEGER, bits: 64, unsigned: true, measures: { wide: true } },
      want: [
        [POSTGRESQL, "numeric(20,0)"],
        [SQLITE, "TEXT"],
        [FIREBIRD, "VARCHAR(255)"],
      ],
    },
    "a decimal": {
      column: { kind: ParquetKind.DECIMAL, precision: 38, scale: 10 },
      want: [
        [POSTGRESQL, "numeric(38,10)"],
        [SQLSERVER, "decimal(38,10)"],
        [SQLITE, "TEXT"],
      ],
    },
    "a decimal past what the engine holds": {
      column: { kind: ParquetKind.DECIMAL, precision: 60, scale: 0 },
      want: [
        [POSTGRESQL, "numeric(60,0)"],
        [SQLSERVER, "nvarchar(255)"],
      ],
    },
    "a double with an infinity": {
      column: { kind: ParquetKind.DOUBLE, measures: { filled: 1n, notFinite: true } },
      want: [
        [POSTGRESQL, "double precision"],
        [MYSQL, "varchar(255)"],
      ],
    },
    "a moment": {
      column: { kind: ParquetKind.INSTANT, measures: { ...years, fraction: 6 } },
      want: [
        [POSTGRESQL, "timestamptz"],
        [SQLSERVER, "datetimeoffset"],
        [MYSQL, "datetime(6)"],
      ],
    },
    "a time of nine digits": {
      column: { kind: ParquetKind.TIMESTAMP, measures: { ...years, fraction: 9 } },
      want: [
        [POSTGRESQL, "text"],
        [ORACLE, "TIMESTAMP(9)"],
        [CLICKHOUSE, "DateTime64(9)"],
      ],
    },
    "a date before the engine's first": {
      column: { kind: ParquetKind.DATE, measures: { filled: 1n, firstYear: 1200, lastYear: 2026 } },
      want: [
        [POSTGRESQL, "date"],
        [CLICKHOUSE, "String"],
      ],
    },
    "long text": {
      column: { kind: ParquetKind.TEXT, measures: { filled: 1n, length: 6000n } },
      want: [
        [MYSQL, "text"],
        [SQLSERVER, "nvarchar(max)"],
        [ORACLE, "CLOB"],
      ],
    },
  };
  for (const [name, tt] of Object.entries(cases)) {
    it(name, () => {
      for (const [engine, want] of tt.want) {
        expect(typeOf(engine, tt.column)?.dataType, Engine[engine]).toBe(want);
      }
    });
  }

  it("names the type that drops a zone, on an engine without one that keeps it", () => {
    const moment: Column = { kind: ParquetKind.INSTANT, measures: years };
    expect(typeOf(MYSQL, moment)?.zoneDropped).toBe("datetime(6)");
    expect(typeOf(POSTGRESQL, moment)?.zoneDropped).toBeUndefined();
  });

  it("keeps many columns of short text within a row", () => {
    const text = column({ kind: ParquetKind.TEXT, measures: { filled: 1n, length: 5n } });
    expect(parquetTypes(MYSQL, [text])[0]?.dataType).toBe("varchar(255)");
    const wide = parquetTypes(
      MYSQL,
      Array.from({ length: 100 }, () => text),
    );
    expect(new Set(wide.map((t) => t.dataType))).toEqual(new Set(["text"]));
  });
});

describe("a Parquet file's notes", () => {
  it("counts the columns that arrive as text", () => {
    const [plain, nested, unknown] = [{}, { nested: true }, { unknown: true }].map(column);
    expect(textNote([plain!])).toBe("");
    expect(textNote([plain!, nested!])).toBe("1 nested column arrives as JSON text.");
    expect(textNote([nested!, nested!, unknown!])).toBe(
      "2 nested columns arrive as JSON text. 1 column's type is not known and is written as text.",
    );
  });

  it("makes a sentence of what the reader found", () => {
    const refusal = create(ParquetRefusalSchema, { detail: "its footer is cut short" });
    expect(foundIn(refusal).message).toBe("Its footer is cut short.");
  });

  it("says after which row a file is damaged", () => {
    const refusal = (reason: ParquetRefusalReason) =>
      refusedAfter(create(ParquetRefusalSchema, { reason, rows: 12_000n }));
    expect(refusal(ParquetRefusalReason.DAMAGED)).toBe("The file is damaged after row 12,000.");
    expect(refusal(ParquetRefusalReason.CHANGED)).toBe("");
  });
});
