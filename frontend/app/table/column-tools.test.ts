import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { filters, sorts, timeOfDay } from "./column-tools";

type Tools = { does?: string[]; refused?: string[] };

// A column of each was sorted by and filtered on its own server, which answered or refused.
const servers: [Engine, sorted: Tools, filtered: Tools][] = [
  [
    Engine.POSTGRESQL,
    {
      does: ["jsonb", "text", "tid", "tsvector", "money", "inet", "int4range", "integer[]"],
      refused: [
        ...["json", "json[]", "xml", "point", "point[]", "box", "circle", "line", "lseg", "path"],
        ...["polygon", "xid", "cid", "aclitem", "pg_snapshot", "refcursor", "jsonpath"],
      ],
    },
    { does: ["json", "xml", "point", "xid", "json[]", "interval", "bytea"] },
  ],
  [
    Engine.COCKROACHDB,
    {
      does: ["jsonb", "geometry", "geography", "box2d", "bigint[]", "inet", "bit varying"],
      refused: ["tsvector", "tsquery", "refcursor", "vector(3)"],
    },
    {},
  ],
  [
    Engine.SQLSERVER,
    {
      does: ["sql_variant", "hierarchyid", "timestamp", "varbinary(max)", "nvarchar(max)"],
      refused: ["text", "ntext", "image", "xml", "geography", "geometry", "json", "vector(3)"],
    },
    {
      does: ["text", "image", "xml", "geography", "json", "vector(3)", "time(7)", "hierarchyid"],
    },
  ],
  [
    Engine.ORACLE,
    {
      does: ["ROWID", "BOOLEAN", "RAW(10)", "INTERVAL DAY(2) TO SECOND(6)", "VARCHAR2(20)", "JSON"],
      refused: [
        ...["CLOB", "NCLOB", "BLOB", "BFILE", "LONG", "LONG RAW", "XMLTYPE", "VECTOR(3,*)"],
        ...["SDO_GEOMETRY", "ANYDATA"],
      ],
    },
    {
      does: ["CLOB", "NCLOB", "BLOB", "BFILE", "JSON", "RAW(10)", "INTERVAL DAY(2) TO SECOND(6)"],
      refused: ["LONG", "LONG RAW", "XMLTYPE", "ROWID", "VECTOR(3,*)", "SDO_GEOMETRY", "ANYDATA"],
    },
  ],
  [
    Engine.CLICKHOUSE,
    { does: ["JSON", "Map(String, Int32)", "AggregateFunction(sum, Int32)", "Point"] },
    {
      does: ["JSON", "Dynamic", "Map(String, Int32)", "Point", "Decimal(76, 2)", "UUID"],
      refused: ["IntervalDay", "Nullable(IntervalDay)"],
    },
  ],
  [
    Engine.TRINO,
    {
      does: [
        ...['row("a" integer, "json" varchar)', "array(integer)", "ipaddress", "varbinary"],
        ...["interval day(2) to second(6)", "time(6) with time zone", "char(3)"],
      ],
      refused: [
        ...["json", "map(varchar, integer)", 'row("a" json)', "array(json)", "HyperLogLog"],
        ...["Geometry", "SphericalGeography", "tdigest", "qdigest(double)"],
      ],
    },
    {
      does: [
        ...["json", "map(integer, varchar(1))", 'row("uuid" integer, "b" varchar)', "varbinary"],
        ...["array(array(varchar(1)))", "array(date)", "array(timestamp(0))", "uuid", "char(3)"],
        ...["ipaddress", "timestamp(3) with time zone", "interval day to second", "time(3)"],
      ],
      refused: [
        ...["array(char(3))", "array(varbinary)", "array(time(0))", "array(uuid)", "tdigest"],
        ...["array(ipaddress)", "array(interval day(1))", "map(date, integer)", "HyperLogLog"],
        ...["array(timestamp(0) with time zone)", "Geometry", "qdigest(double)"],
      ],
    },
  ],
  [
    Engine.ELASTICSEARCH,
    { does: ["date", "ip", "keyword", "boolean"], refused: ["binary", "geo_point", "text"] },
    { does: ["date", "ip", "keyword", "boolean"], refused: ["binary", "geo_point", "text"] },
  ],
  [
    Engine.OPENSEARCH,
    {
      does: ["date", "ip", "keyword", "boolean"],
      refused: ["binary", "geo_point", "nested", "object", "text"],
    },
    {
      does: ["date", "keyword", "boolean", "text"],
      refused: ["binary", "geo_point", "nested", "object", "ip"],
    },
  ],
];

describe.each(servers)("%#", (engine, sorted, filtered) => {
  const types = (takes: typeof sorts, named: string[] = []) =>
    named.filter((dataType) => takes(engine, { dataType, comment: "" }));
  it(`${Engine[engine]} sorts by what it orders`, () => {
    expect(types(sorts, sorted.does)).toEqual(sorted.does ?? []);
    expect(types(sorts, sorted.refused)).toEqual([]);
  });
  it(`${Engine[engine]} filters on what it compares`, () => {
    expect(types(filters, filtered.does)).toEqual(filtered.does ?? []);
    expect(types(filters, filtered.refused)).toEqual([]);
  });
});

describe("a search engine's text", () => {
  it("is sorted and filtered by a keyword beside it", () => {
    const text = (name: string) => ({
      dataType: "text",
      comment: `also indexed as ${name} (keyword)`,
    });
    expect(sorts(Engine.ELASTICSEARCH, text("raw"))).toBe(true);
    expect(filters(Engine.ELASTICSEARCH, text("raw"))).toBe(true);
    expect(sorts(Engine.OPENSEARCH, text("keyword"))).toBe(true);
    expect(sorts(Engine.OPENSEARCH, text("raw"))).toBe(false);
  });
});

describe("timeOfDay", () => {
  it("is a time and no timestamp", () => {
    const times = ["time", "time without time zone", "time(3)", "timetz", "time with time zone"];
    const clickhouse = ["Time", "Time64(3)", "Nullable(Time64(3))"];
    const others = [
      "timestamp",
      "timestamp(3) with time zone",
      "datetime",
      "date",
      "DateTime64(3)",
    ];
    expect([...times, ...clickhouse, ...others].filter(timeOfDay)).toEqual([
      ...times,
      ...clickhouse,
    ]);
  });
});
