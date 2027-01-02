import type { ColumnDetails } from "~/gen/dbselect/v1/catalog_pb";
import { Engine } from "~/gen/dbselect/v1/connection_pb";

type Column = Pick<ColumnDetails, "dataType" | "comment">;

/** typeIn is a column's type without the names of a row's fields, which are in quotes. */
const typeIn = ({ dataType }: Column) => dataType.toLowerCase().replace(/"[^"]*"/g, "");

/**
 * UNSORTED are the types whose values an engine puts in no order: its ORDER BY refuses a column of one. ClickHouse's
 * Variant and Dynamic are sorted under a setting of the server's, which its refusal names.
 */
const UNSORTED: Partial<Record<Engine, RegExp>> = {
  [Engine.POSTGRESQL]:
    /^(json|xml|point|box|circle|line|lseg|path|polygon|[xc]id|aclitem|(txid|pg)_snapshot|refcursor|jsonpath)(\[\])*$/,
  [Engine.COCKROACHDB]: /^(tsvector|tsquery|refcursor|jsonpath|vector(\(\d+\))?)$/,
  [Engine.SQLSERVER]: /^(text|ntext|image|xml|json|vector(\(.*\))?|geography|geometry)$/,
  [Engine.ORACLE]: /^(n?clob|blob|bfile|long( raw)?|xmltype|vector(\(.*\))?|sdo_geometry|anydata)$/,
  [Engine.TRINO]:
    /\b(json|map\(|hyperloglog|p4hyperloglog|[qt]digest|setdigest|geometry|sphericalgeography)/,
  [Engine.ELASTICSEARCH]: /^((geo_)?(point|shape)|binary)$/,
  [Engine.OPENSEARCH]: /^((geo_)?(point|shape)|binary|object|nested|flat_object)$/,
};

/** UNFILTERED are the types that an engine compares with no number and has no text of for its LIKE. */
const UNFILTERED: Partial<Record<Engine, RegExp>> = {
  [Engine.CLICKHOUSE]: /^(nullable\()?interval/,
  [Engine.ORACLE]: /^(long( raw)?|xmltype|rowid|vector(\(.*\))?|sdo_geometry|anydata)$/,
  // What Trino shows as JSON is searched as JSON, which it makes of these in none.
  [Engine.TRINO]:
    /hyperloglog|[qt]digest|setdigest|geometry|sphericalgeography|^(array|map|row)\(.*(\bchar\(|varbinary|\btime\b|time zone|uuid|ipaddress|interval|map\((date|timestamp))|^map\((date|timestamp)/,
  [Engine.ELASTICSEARCH]: /^((geo_)?(point|shape)|binary)$/,
  [Engine.OPENSEARCH]: /^((geo_)?(point|shape)|binary|ip|object|nested|flat_object)$/,
};

/** sorts reports a column that the engine orders rows by. */
export function sorts(engine: Engine, column: Column): boolean {
  const type = typeIn(column);
  // A text field is kept as its words, and sorted by a keyword: OpenSearch's SQL by one of that name alone.
  if (type === "text" && engine === Engine.OPENSEARCH) {
    return /\bkeyword \(keyword\)/.test(column.comment);
  }
  return !UNSORTED[engine]?.test(type) && !wordsAlone(engine, type, column.comment);
}

/** filters reports a column whose header's filter the engine answers. */
export function filters(engine: Engine, column: Column): boolean {
  const type = typeIn(column);
  return !UNFILTERED[engine]?.test(type) && !wordsAlone(engine, type, column.comment);
}

/** wordsAlone is an Elasticsearch text field without a keyword beside it, whose SQL reads it by MATCH alone. */
function wordsAlone(engine: Engine, type: string, comment: string): boolean {
  return engine === Engine.ELASTICSEARCH && type === "text" && !/\(keyword\)/.test(comment);
}

/** timeOfDay is a type without a day, which no range of dates finds: a time, not a timestamp or a DATETIME. */
export function timeOfDay(dataType: string): boolean {
  return /^(nullable\()?time(64|tz)?\b/i.test(dataType);
}
