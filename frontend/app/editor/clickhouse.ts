import { SQLDialect } from "@codemirror/lang-sql";

const keywords =
  "add after alias all alter and anti any apply array as asc asof attach between both by case cast check cluster " +
  "codec collate column columns comment constraint create cross cube current database databases deduplicate " +
  "default delete desc describe detach dictionaries dictionary distinct div drop else empty end engine ephemeral " +
  "except exchange exists explain false fetch fill final first following for format freeze from full function " +
  "functions global grant granularity group grouping having if ilike in index inf inner insert interpolate " +
  "intersect interval into is join key kill last lateral left like limit live local materialize materialized " +
  "mod modify move nan natural next not null nulls offset on only optimize or order outer over partition paste " +
  "populate preceding prewhere primary projection range recompress refresh rename replace revoke right rollup " +
  "row rows sample select semi set settings show step sync system table tables temporary then ties to top " +
  "totals truncate ttl type unbounded union update use using values view watch when where window with";

const types =
  "aggregatefunction array bfloat16 bool boolean date date32 datetime datetime64 decimal decimal32 decimal64 " +
  "decimal128 decimal256 dynamic enum enum8 enum16 fixedstring float32 float64 int8 int16 int32 int64 int128 " +
  "int256 ipv4 ipv6 json linestring lowcardinality map multilinestring multipolygon nested nothing nullable " +
  "point polygon ring simpleaggregatefunction string time time64 tuple uint8 uint16 uint32 uint64 uint128 " +
  "uint256 uuid variant";

const builtin =
  "abs any anylast argmax argmin arrayfilter arrayjoin arraymap avg avgif ceil coalesce concat count countif " +
  "dictget empty finalizeaggregation floor formatdatetime grouparray has if ifnull isnull length lower max " +
  "median min multiif now parsedatetimebesteffort position quantile quantiles replaceall round splitbychar " +
  "substring sum sumif summerge sumstate todate todate32 todatetime todatetime64 todecimal64 tofloat64 " +
  "toint64 tostartofday tostartofhour tostartofmonth tostartofweek tostring touint64 toyear today topk " +
  "toyyyymm uniq uniqexact upper yesterday";

/**
 * ClickHouse is CodeMirror's dialect for ClickHouse's SQL, which CodeMirror does not ship: a name is quoted in
 * backticks or double quotes, a backslash escapes in a string, # and // start a comment, and $$…$$ holds text.
 */
export const ClickHouse = SQLDialect.define({
  keywords,
  types,
  builtin,
  identifierQuotes: '`"',
  backslashEscapes: true,
  hashComments: true,
  slashComments: true,
  doubleDollarQuotedStrings: true,
  operatorChars: "*+-/%<>!=|?:",
});
