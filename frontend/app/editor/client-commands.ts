import type { Completion, CompletionSource } from "@codemirror/autocomplete";
import { syntaxTree } from "@codemirror/language";

import type { ClientCommand } from "~/gen/dbselect/v1/connection_pb";

/** Where a backslash is text. */
const TEXT = new Set(["String", "QuotedIdentifier", "LineComment", "BlockComment"]);

const TYPED = /^\\[\w+]*$/;

/**
 * clientCommands completes the commands of the database's own client, psql's \dt, where one may stand: after a
 * backslash that starts a line or follows a semicolon.
 */
export function clientCommands(
  commands: readonly Pick<ClientCommand, "name" | "arguments" | "description">[],
): CompletionSource | undefined {
  if (commands.length === 0) {
    return undefined;
  }
  const options = commands.map((c, i): Completion => ({
    label: c.name,
    displayLabel: c.arguments ? `${c.name} ${c.arguments}` : c.name,
    detail: c.description,
    type: "keyword",
    // They are listed as they are declared, the common ones first.
    sortText: String(i).padStart(3, "0"),
  }));
  return (context) => {
    const typed = context.matchBefore(/(?:^|;)\s*\\[\w+]*$/);
    const from = typed ? typed.from + typed.text.lastIndexOf("\\") : -1;
    if (from < 0 || TEXT.has(syntaxTree(context.state).resolveInner(from, -1).name)) {
      return null;
    }
    return { from, options, validFor: TYPED };
  };
}
