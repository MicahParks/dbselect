import { nameOf } from "./resolve";
import type { Statement, Token } from "./tokens";

/** NoWhere is an UPDATE or a DELETE with no WHERE of its own level, as the server's refusal names one. */
export interface NoWhere {
  verb: "UPDATE" | "DELETE";
  /** table is the table it names, as written; empty where a query stands in its place. */
  table: string;
  /** everyRow is one that no join, second table, limit, or partition narrows either. */
  everyRow: boolean;
  /** from and to are its verb's. */
  from: number;
  to: number;
}

const words = (text: string) => new Set(text.split(" "));

const DEFINITIONS = words("CREATE ALTER RECREATE DROP GRANT REVOKE COMMENT PREPARE");
const VERBS = words("SELECT INSERT UPDATE DELETE MERGE REPLACE VALUES TABLE");
const BLOCK_LEADS = words("BEGIN THEN ELSE LOOP DO");
const BATCH_NEVER = words("ON FOR AFTER OF OR THEN GRANT DENY REVOKE");
const BATCH_STARTS = words(
  "SELECT INSERT UPDATE DELETE MERGE EXEC EXECUTE DECLARE IF ELSE WHILE BEGIN END COMMIT ROLLBACK SAVE PRINT RETURN " +
    "CREATE ALTER DROP TRUNCATE USE OPEN FETCH CLOSE DEALLOCATE WAITFOR THROW RAISERROR GOTO GRANT REVOKE DENY",
);
// PostgreSQL takes ANALYSE for ANALYZE.
const MEASURED = words("ANALYZE ANALYSE");
const NOT_A_TABLE = words("SET WHERE STATISTICS OF ON AS");
const MODIFIERS = words("FROM ONLY LOW_PRIORITY QUICK IGNORE");
const NARROWS = words("JOIN APPLY USING LIMIT TOP FETCH ROWS PARTITION PORTION HISTORY");

/**
 * withoutWhere are the UPDATEs and DELETEs of a statement that have no WHERE. The server decides what is asked about
 * as a run starts; this says so before one, by the same rules (testdata/nowhere.json holds both to them).
 */
export function withoutWhere({ tokens, program }: Statement, dialect: string): NoWhere[] {
  const batch = dialect === "MSSQL";
  const lead = tokens[0]?.upper ?? "";
  if (
    program ||
    (!batch && DEFINITIONS.has(lead)) ||
    (lead === "EXPLAIN" && !tokens.some((t) => MEASURED.has(t.upper)))
  ) {
    return [];
  }
  // A block's statements arrive one by one, each ended by its semicolon, so any of its words may lead one.
  const block = dialect === "PLSQL" || dialect === "Firebird";
  const out: NoWhere[] = [];
  tokens.forEach((_, i) => {
    if (starts(tokens, i, batch, block)) {
      const found = write(tokens, i, batch);
      if (found) {
        out.push(found);
      }
    }
  });
  return out;
}

function starts(tokens: Token[], i: number, batch: boolean, block: boolean): boolean {
  const token = tokens[i]!;
  const next = tokens[i + 1];
  if ((token.upper !== "UPDATE" && token.upper !== "DELETE") || !next) {
    return false;
  }
  if (
    next.kind === "word"
      ? NOT_A_TABLE.has(next.upper)
      : next.kind !== "quoted" && (next.text !== "(" || i > 0)
  ) {
    return false;
  }
  const before = tokens[i - 1];
  if (!before || before.text === "(") {
    return true;
  }
  if (block && BLOCK_LEADS.has(before.upper)) {
    return true;
  }
  if (batch) {
    return (
      token.depth === 0 &&
      before.text !== "," &&
      before.text !== "." &&
      !BATCH_NEVER.has(before.upper)
    );
  }
  // The verb of a WITH or of an EXPLAIN ANALYZE is the first one at its level.
  let first = token;
  for (let j = i - 1; j >= 0 && tokens[j]!.depth >= token.depth; j--) {
    if (tokens[j]!.depth > token.depth) {
      continue;
    }
    if (VERBS.has(tokens[j]!.upper)) {
      return false;
    }
    first = tokens[j]!;
  }
  return first.upper === "WITH"
    ? before.text === ")"
    : ["EXPLAIN", "ANALYZE", "DESCRIBE", "DESC"].includes(first.upper);
}

/** write reads the UPDATE or DELETE at i to the end of its level, and is undefined where a WHERE is there. */
function write(tokens: Token[], i: number, batch: boolean): NoWhere | undefined {
  const verb = tokens[i]!;
  const name = tableAt(tokens, i + 1);
  let table = "";
  let end = name;
  if (tokens[name] && tokens[name].kind !== "mark") {
    table = nameOf(tokens[name]).written;
    while (tokens[end + 1]?.text === "." && tokens[end + 2]) {
      end += 2;
      table += `.${tokens[end]!.text}`;
    }
  }
  let everyRow = table !== "";
  let cases = 0;
  let set = false;
  for (let j = i + 1; j < tokens.length; j++) {
    const token = tokens[j]!;
    const upper = token.upper;
    if (token.depth < verb.depth) {
      break;
    }
    if (token.depth > verb.depth) {
      continue;
    }
    if (
      batch &&
      cases === 0 &&
      (BATCH_STARTS.has(upper) || (upper === "SET" && (set || verb.upper === "DELETE")))
    ) {
      break;
    }
    if (upper === "WHERE") {
      return undefined;
    }
    if (upper === "CASE") {
      cases++;
    } else if (upper === "END" && cases > 0) {
      cases--;
    } else if (upper === "SET") {
      set = true;
    } else if (
      NARROWS.has(upper) ||
      (upper === "FROM" && j > name) ||
      (token.text === "," && !set)
    ) {
      everyRow = false;
    }
  }
  return {
    verb: verb.upper as NoWhere["verb"],
    table,
    everyRow,
    from: verb.from,
    to: verb.to,
  };
}

/** tableAt is the index of the table's name from i on, past the words that may stand before it. */
function tableAt(tokens: Token[], i: number): number {
  for (;;) {
    const upper = tokens[i]?.upper ?? "";
    if (MODIFIERS.has(upper)) {
      i++;
    } else if (upper === "OR") {
      i += 2;
    } else if (upper === "TOP") {
      const depth = tokens[i]!.depth;
      i++;
      if (tokens[i]?.text === "(") {
        do {
          i++;
        } while (tokens[i] && tokens[i]!.depth > depth);
      }
      i++;
      if (tokens[i]?.upper === "PERCENT") {
        i++;
      }
    } else {
      return i;
    }
  }
}

/** saysNoWhere is what an UPDATE or DELETE with no WHERE does, in words. */
export function saysNoWhere({ verb, table, everyRow }: Omit<NoWhere, "from" | "to">): string {
  const does = verb === "UPDATE" ? "updates" : "deletes";
  return everyRow
    ? `No WHERE: this ${does} every row of ${table}.`
    : `No WHERE: this ${does} every row its other words leave it.`;
}
