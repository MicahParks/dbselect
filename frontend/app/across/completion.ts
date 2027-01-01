import type { Completion, CompletionSource } from "@codemirror/autocomplete";
import type { SQLNamespace } from "@codemirror/lang-sql";

import { typedAlone } from "~/editor/completion";
import { type Listed, namespaceOf, unquoted, written } from "./model";

/** Below the connections' own names, which have no boost, and the keywords, which lang-sql boosts by -1. */
const TABLE_BOOST = -2;

/**
 * acrossCompletion is what the editor of a query across connections completes from: each connection's name and,
 * after it, its tables; and for a table's name typed alone, the table written with its connection.
 */
export function acrossCompletion(listed: Listed[]): {
  schema: SQLNamespace;
  otherSchemas: CompletionSource | undefined;
} {
  const options: Completion[] = [];
  for (const { source, relations } of listed) {
    for (const relation of relations) {
      options.push({
        label: relation.name,
        detail: unquoted(source.sqlName),
        type: "type",
        apply: written(source.sqlName, relation.name),
        boost: TABLE_BOOST,
      });
    }
  }
  return { schema: namespaceOf(listed), otherSchemas: typedAlone(options) };
}
