import { Engine } from "~/gen/dbselect/v1/connection_pb";

const words = (text: string) => new Set(text.split(/\s+/));

const POSTGRESQL = words(
  `all analyse analyze and any array as asc asymmetric authorization binary both case cast check collate collation
  column concurrently constraint create cross current_catalog current_date current_role current_schema current_time
  current_timestamp current_user default deferrable desc distinct do else end except false fetch for foreign freeze
  from full grant group having ilike in index initially inner intersect into is isnull join lateral leading left like
  limit localtime localtimestamp natural not nothing notnull null offset on only or order outer overlaps placing
  primary references returning right select session_user similar some symmetric system_user table tablesample then to
  trailing true union unique user using variadic verbose when where window with`,
);

const MYSQL = words(
  `accessible add all alter analyze and as asc asensitive before between bigint binary blob both by call cascade case
  change char character check collate column condition constraint continue convert create cross cube cume_dist
  current_date current_role current_time current_timestamp current_user cursor database databases day_hour
  day_microsecond day_minute day_second dec decimal declare default delayed delete dense_rank desc describe
  deterministic distinct distinctrow div do_domain_ids double drop dual each else elseif empty enclosed escaped except
  exists exit explain false fetch first_value float float4 float8 for force foreign from fulltext function general
  generated get grant group grouping groups having high_priority hour_microsecond hour_minute hour_second if ignore
  ignore_domain_ids ignore_server_ids in index infile inner inout insensitive insert int int1 int2 int3 int4 int8
  integer intersect interval into io_after_gtids io_before_gtids is iterate join json_table key keys kill lag
  last_value lateral lead leading leave left like limit linear lines load localtime localtimestamp lock long longblob
  longtext loop low_priority master_heartbeat_period match maxvalue mediumblob mediumint mediumtext middleint
  minute_microsecond minute_second mod modifies natural no_write_to_binlog not nth_value ntile null numeric of offset
  on optimize optimizer_costs option optionally or order out outer outfile over page_checksum parse_vcol_expr
  partition percent_rank precision primary procedure purge qualify range rank read read_write reads real recursive
  ref_system_id references regexp release rename repeat replace require resignal restrict return returning revoke
  right rlike row row_number rows schema schemas second_microsecond select sensitive separator set show signal slow
  smallint spatial specific sql sql_big_result sql_calc_found_rows sql_small_result sqlexception sqlstate sqlwarning
  ssl starting stats_auto_recalc stats_persistent stats_sample_pages stored straight_join system table tablesample
  terminated then tinyblob tinyint tinytext to trailing trigger true undo union unique unlock unsigned update usage
  use using utc_date utc_time utc_timestamp values varbinary varchar varcharacter varying virtual when where while
  window with write xor year_month zerofill`,
);

const SQLITE = words(
  `add all alter and as autoincrement between case check collate commit constraint create cross current_date
  current_time current_timestamp default deferrable delete distinct drop else escape except exists foreign from full
  group having if in index inner insert intersect into is isnull join left limit natural not nothing notnull null on
  or order outer primary references returning right select set table then to transaction union unique update using
  values when where`,
);

const SQLSERVER = words(
  `add all alter and any as asc authorization backup begin between break browse bulk by cascade case check checkpoint
  close clustered coalesce collate column commit compute constraint contains containstable continue convert create
  cross current current_date current_time current_timestamp current_user cursor database dbcc deallocate declare
  default delete deny desc disk distinct distributed double drop dump else end errlvl escape except exec execute
  exists exit external fetch file fillfactor for foreign freetext freetexttable from full function goto grant group
  having holdlock identity identity_insert identitycol if in index inner insert intersect into is join key kill left
  like lineno load merge national nocheck nonclustered not null nullif of off offsets on open opendatasource openquery
  openrowset openxml option or order outer over percent pivot plan precision primary print proc procedure public
  raiserror read readtext reconfigure references replication restore restrict return revert revoke right rollback
  rowcount rowguidcol rule save schema securityaudit select semantickeyphrasetable semanticsimilaritydetailstable
  semanticsimilaritytable session_user set setuser shutdown some statistics system_user table tablesample textsize then
  to top tran transaction trigger truncate try_convert tsequal union unique unpivot update updatetext use user values
  varying view waitfor when where while with within writetext`,
);

const ORACLE = words(
  `access add all alter and any as asc audit between by char check cluster column column_value comment compress connect
  create current date decimal default delete desc distinct drop else exclusive exists file float for from grant group
  having identified immediate in increment index initial insert integer intersect into is level like lock long
  maxextents minus mlslabel mode modify nested_table_id noaudit nocompress not nowait null number of offline on online
  option or order pctfree prior public raw rename resource revoke row rowid rownum rows select session set share size
  smallint start successful synonym sysdate table then to trigger uid union unique update user validate values varchar
  varchar2 view whenever where with`,
);

const FIREBIRD = words(
  `add admin all alter and any as at avg begin between bigint binary bit_length blob boolean both by case cast char
  char_length character character_length check close collate column comment commit connect constraint corr count
  covar_pop covar_samp create cross current current_connection current_date current_role current_time
  current_timestamp current_transaction current_user cursor date day dec decfloat decimal declare default delete
  deleting deterministic disconnect distinct double drop else end escape execute exists external extract false fetch
  filter float for foreign from full function gdscode global grant group having hour in index inner insensitive insert
  inserting int int128 integer into is join lateral leading left like local localtime localtimestamp long lower max
  merge min minute month national natural nchar no not null numeric octet_length of offset on only open or order outer
  over parameter plan position post_event precision primary procedure publication real record_version recreate
  recursive references regr_avgx regr_avgy regr_count regr_intercept regr_r2 regr_slope regr_sxx regr_sxy regr_syy
  release resetting return returning_values returns revoke right rollback row row_count rows savepoint scroll second
  select sensitive set similar smallint some sqlcode sqlstate start stddev_pop stddev_samp sum table then time
  timestamp timezone_hour timezone_minute to trailing trigger trim true unbounded union unique unknown update updating
  upper user using value values var_pop var_samp varbinary varchar variable varying view when where while window with
  without year`,
);

const TRINO = words(
  `alter and as between by case cast constraint create cross cube current_catalog current_date current_path
  current_role current_schema current_time current_timestamp current_user deallocate delete describe distinct drop else
  end escape except execute exists extract false for from full group grouping having in inner insert intersect into is
  join json_array json_exists json_object json_query json_table json_value left like listagg localtime localtimestamp
  natural normalize not null on or order outer prepare recursive right rollup select skip table then trim true uescape
  union unnest using values when where with`,
);

const CLICKHOUSE = words(
  `all and any anti array as asc asof between by case cast cross desc distinct div else end except exists false final
  format from full global group having ilike in inner insert intersect interval into is join left like limit mod not
  null offset on or order outer prewhere right sample select semi settings then true union using values when where
  window with`,
);

const RESERVED: Partial<Record<Engine, Set<string>>> = {
  [Engine.POSTGRESQL]: POSTGRESQL,
  [Engine.COCKROACHDB]: POSTGRESQL,
  [Engine.MYSQL]: MYSQL,
  [Engine.MARIADB]: MYSQL,
  [Engine.SQLITE]: SQLITE,
  [Engine.ACCESS]: SQLITE,
  [Engine.ACROSS]: SQLITE,
  [Engine.SQLSERVER]: SQLSERVER,
  [Engine.ORACLE]: ORACLE,
  [Engine.FIREBIRD]: FIREBIRD,
  [Engine.TRINO]: TRINO,
  [Engine.CLICKHOUSE]: CLICKHOUSE,
};

/** reserved reports a word the engine's SQL takes for a name only in quotes. */
export function reserved(engine: Engine, name: string): boolean {
  return RESERVED[engine]?.has(name.toLowerCase()) ?? false;
}
