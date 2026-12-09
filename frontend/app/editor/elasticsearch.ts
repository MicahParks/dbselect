import { SQLDialect } from "@codemirror/lang-sql";

const keywords =
  "all and analyzed as asc between by case cast catalog catalogs columns convert current_date " +
  "current_time current_timestamp day days debug desc describe distinct else end escape executable exists " +
  "explain extract false first for format frozen from full functions graphviz group having hour hours in " +
  "include is last like limit mapped minute minutes month months not null nulls on optimized or order parsed " +
  "physical pivot plan query rlike schemas second seconds select show sys tables text then to top true type " +
  "types using verify when where with year years";

const types =
  "bigint binary boolean byte date datetime double float geo_point geo_shape half_float integer interval ip " +
  "keyword long real scaled_float short smallint text time timestamp tinyint unsigned_long varchar version";

const builtin =
  "abs acos ascii asin atan atan2 avg bit_length cbrt ceil ceiling char char_length coalesce concat cos cosh " +
  "cot count curdate curtime date_add date_diff date_format date_parse date_part date_trunc datetime_format " +
  "datetime_parse day_name day_of_month day_of_week day_of_year degrees e exp expm1 first_value floor format " +
  "greatest histogram hour_of_day ifnull iif insert isnull isodayofweek isoweekofyear kurtosis last_value lcase " +
  "least left length locate log log10 ltrim mad match max min minute_of_day minute_of_hour month_name " +
  "month_of_year mod nullif nvl octet_length percentile percentile_rank pi position power quarter radians rand " +
  "repeat replace right round rtrim score second_of_minute sign sin sinh skewness space sqrt st_aswkt " +
  "st_distance st_geometrytype st_wkttosql st_x st_y st_z startswith stddev_pop stddev_samp substring sum " +
  "sum_of_squares tan time_parse to_char trim truncate ucase var_pop var_samp week_of_year";

/**
 * Elasticsearch is CodeMirror's dialect for Elasticsearch's SQL, which CodeMirror does not ship: a name is quoted
 * in double quotes or backticks, a string takes no backslash escape, and its functions are its own.
 */
export const Elasticsearch = SQLDialect.define({
  keywords,
  types,
  builtin,
  identifierQuotes: '"`',
  operatorChars: "*+-/%<>!=:",
});

const openSearchKeywords =
  "all and as asc between by case cast columns desc describe distinct else end escape exists false first from " +
  "full group having in inner interval is join left like limit last not null nulls offset on or order outer " +
  "regexp right select show tables then true when where";

const openSearchBuiltin =
  "abs acos adddate addtime ascii asin atan atan2 avg cbrt ceil ceiling coalesce concat concat_ws conv convert_tz " +
  "cos cot count crc32 curdate current_date current_time current_timestamp curtime date date_add date_format " +
  "date_sub datediff datetime day dayname dayofmonth dayofweek dayofyear degrees e exp extract floor " +
  "from_days from_unixtime get_format highlight hour if ifnull isnotnull isnull last_day left length ln locate " +
  "log log10 log2 lower ltrim match match_bool_prefix match_phrase match_phrase_prefix match_query matchphrase " +
  "max microsecond min minute mod month monthname multi_match nested now nullif nvl period_add period_diff pi " +
  "position pow power quarter query query_string radians rand replace reverse right round rtrim score " +
  "score_query scorequery sec_to_time second sign signum simple_query_string sin sqrt std stddev stddev_pop " +
  "stddev_samp str_to_date subdate substr substring subtime sum sysdate tan time time_format time_to_sec " +
  "timediff timestamp timestampadd timestampdiff to_days to_seconds trim truncate typeof unix_timestamp upper " +
  "utc_date utc_time utc_timestamp var_pop var_samp variance week weekday weekofyear wildcard_query wildcardquery " +
  "year yearweek";

/**
 * OpenSearch is CodeMirror's dialect for OpenSearch's SQL: a name is quoted in backticks, a string in either quote,
 * and a backslash escapes in a string.
 */
export const OpenSearch = SQLDialect.define({
  keywords: openSearchKeywords,
  types,
  builtin: openSearchBuiltin,
  identifierQuotes: "`",
  backslashEscapes: true,
  doubleQuotedStrings: true,
  operatorChars: "*+-/%<>!=",
});
