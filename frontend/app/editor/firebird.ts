import { SQLDialect } from "@codemirror/lang-sql";

const keywords =
  "active add admin after all alter and any as asc ascending at auto autonomous avg before begin between " +
  "block both break by cascade case cast character check close coalesce collate column comment commit " +
  "committed computed conditional constraint containing continue create cross current current_connection " +
  "current_date current_role current_time current_timestamp current_transaction current_user cursor database " +
  "declare default delete desc descending distinct do domain drop else end entry escape exception execute " +
  "exists exit external extract fetch filter first for foreign from full function gdscode generated " +
  "generator gen_id global grant group having identity if in inactive index inner insert into is isolation " +
  "join key last leading leave left level like list lock matched matching merge minute natural next no not " +
  "null nulls of offset on only open or order outer over package parameter partition plan position " +
  "post_event primary privileges procedure read recreate recursive references release replace restart " +
  "retain returning returns revoke right role rollback row_count rows savepoint schema second select " +
  "sequence set similar skip snapshot some stability starting statement substring suspend table temporary " +
  "then ties to trailing transaction trigger trim union unique update updating use user using value values " +
  "variable view wait when where while with work";

const types =
  "bigint binary blob boolean char character cstring date decfloat decimal double float int int128 integer " +
  "numeric octets precision real smallint sub_type text time timestamp varbinary varchar varying zone";

const builtin =
  "abs ascii_char ascii_val bin_and bin_or bin_shl bin_shr bin_xor ceiling char_length char_to_uuid " +
  "dateadd datediff decode extract first_value floor gen_uuid hash iif lag last_value lead left lower " +
  "lpad max maxvalue min minvalue mod nullif octet_length overlay pi power rand rdb$get_context " +
  "rdb$set_context replace reverse right round row_number rpad sign sqrt sum trunc upper uuid_to_char";

/**
 * Firebird is CodeMirror's dialect for Firebird's SQL and PSQL, which CodeMirror does not ship: a name is quoted
 * in double quotes and a string doubles its quote, as standard SQL, and || joins text.
 */
export const Firebird = SQLDialect.define({
  keywords,
  types,
  builtin,
  identifierQuotes: '"',
  operatorChars: "*+-/<>!=|^~",
});
