import { SQLDialect } from "@codemirror/lang-sql";

const keywords =
  "add admin after all alter analyze and any as asc at authorization begin bernoulli between both by call " +
  "cascade case cast catalog catalogs column columns comment commit committed conditional constraint copartition " +
  "count create cross cube current data deallocate declare default define definer delete deny desc describe " +
  "descriptor deterministic distinct distributed do drop else elseif empty end error escape except excluding " +
  "execute exists explain extract false fetch filter final first following for format from full function " +
  "functions grace grant granted grants graphviz group grouping groups having hour if ignore immediate in " +
  "including initial inner input insert intersect into invoker io is isolation iterate join json keep key keys " +
  "language last lateral leading leave left level like limit listagg local logical loop match matched matches " +
  "materialized measures merge natural next nfc nfd nfkc nfkd no none normalize not null nullif nulls object of " +
  "offset omit on one only option or order ordinality outer output over overflow partition partitions passing " +
  "past path pattern per period permute plan position preceding prepare privileges properties prune quotes " +
  "range read recursive refresh rename repeat repeatable replace reset respect restrict return returning " +
  "returns revoke right role roles rollback rollup row rows running scalar schema schemas security seek select " +
  "serializable session set sets show some start stats subset substring system table tables tablesample text " +
  "then ties to trailing transaction trim true truncate try type unbounded uncommitted unconditional union " +
  "unique unknown unmatched unnest until update use user using utf16 utf32 utf8 validate value values verbose " +
  "version view when where while window with within without work wrapper write zone";

const types =
  "array bigint boolean char date decimal double geometry hyperloglog integer interval ipaddress json map " +
  "number p4hyperloglog qdigest real row setdigest smallint tdigest time timestamp tinyint uuid varbinary " +
  "varchar variant";

const builtin =
  "abs approx_distinct approx_percentile approx_set arbitrary array_agg array_join avg bool_and bool_or " +
  "cardinality ceil ceiling coalesce concat contains count_if current_catalog current_date current_schema " +
  "current_time current_timestamp current_user date_add date_diff date_format date_parse date_trunc day " +
  "element_at filter flatten floor format_datetime from_iso8601_timestamp from_unixtime greatest json_extract " +
  "json_extract_scalar json_format json_parse least length lower map_agg map_keys map_values max max_by min " +
  "min_by month now random reduce regexp_extract regexp_like regexp_replace round sequence split split_part " +
  "strpos substr sum to_unixtime transform try_cast typeof upper year";

/**
 * Trino is CodeMirror's dialect for Trino's SQL, which CodeMirror does not ship: a name is quoted in double
 * quotes alone, and a string takes no backslash escape.
 */
export const Trino = SQLDialect.define({
  keywords,
  types,
  builtin,
  operatorChars: "*+-/%<>!=|",
});
