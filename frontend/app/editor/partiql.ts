import { SQLDialect } from "@codemirror/lang-sql";

const keywords =
  "all_new all_old and asc between by delete desc exists false from in insert into is missing modified_new " +
  "modified_old not null or order remove returning select set true update value where";

const builtin =
  "attribute_type begins_with contains exists list_append missing set_add set_delete size";

/** types are DynamoDB's own, which attribute_type names. */
const types = "b bool bs l m n ns null s ss";

/**
 * PartiQL is CodeMirror's dialect for DynamoDB's PartiQL: a name is quoted in double quotes, a string in single
 * quotes with no backslash escape, a set is <<…>>, and a map is {'key': value}.
 */
export const PartiQL = SQLDialect.define({
  keywords,
  types,
  builtin,
  operatorChars: "*+-/%<>!=|",
});
