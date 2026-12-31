import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

import type { RunTarget } from "~/editor/sql-editor";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import {
  ExplainMode,
  RowWrite,
  type StatementText,
  type WritesNeedConfirming,
  type WriteWithoutWhere,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import { countOf, formatCount } from "~/lib/text";
import type { WriteAsk } from "./confirm-writes";
import type { Parameters } from "./parameters";
import { WithValues } from "./ran-with";

const verbOf = (write: WriteWithoutWhere) =>
  write.write === RowWrite.DELETE
    ? { sql: "DELETE", does: "deletes", title: "Delete" }
    : { sql: "UPDATE", does: "updates", title: "Update" };

/** does is what a write with no WHERE does, after "it ": every row of its table, unless other words narrow it. */
function does(write: WriteWithoutWhere): ReactNode {
  const verb = verbOf(write);
  return write.everyRow ? (
    <>
      {verb.does} every row of <code className="mono">{write.table}</code>
    </>
  ) : (
    `${verb.does} every row its other words leave it`
  );
}

/** RunWords are what differs between the runs that ask: a tab's, and an export's. */
export interface RunWords {
  /** unit is what the connection calls a statement. */
  unit: string;
  /** title and lead are asked with on a connection that confirms writes. */
  title: string;
  lead: ReactNode;
  confirmLabel: string;
  /** ends is what becomes of the writes, asked with where nothing confirms writes. */
  ends: (one: boolean) => string | undefined;
  /** values are the parameters' the run is sent with, said under each statement that names one. */
  values?: Parameters;
}

const BEGINS = /(^|;)\s*(BEGIN|START\s+TRANSACTION|SET\s+TRANSACTION)\b/i;

/**
 * endsOf is what becomes of a tab's writes once they have run: committed there and then, unless a transaction holds
 * them. Of a run that begins one itself it says nothing, since where each write falls is the run's own affair.
 */
export function endsOf({
  engine,
  target,
  explain,
  inTransaction,
}: {
  engine: Engine;
  target: RunTarget;
  explain: ExplainMode;
  inTransaction: boolean;
}): RunWords["ends"] {
  return (one) => {
    if (explain === ExplainMode.ANALYZE) {
      return "Explain analyze runs it to measure it, then rolls it back.";
    }
    if (inTransaction) {
      return one
        ? "It runs in this tab's open transaction, so Rollback undoes it."
        : "They run in this tab's open transaction, so Rollback undoes them.";
    }
    // Oracle's every write opens a transaction.
    if (engine === Engine.ORACLE) {
      return one
        ? "It waits in this tab's transaction for Commit, and Rollback undoes it."
        : "They wait in this tab's transaction for Commit, and Rollback undoes them.";
    }
    if (target.cursor === undefined && BEGINS.test(target.text)) {
      return undefined;
    }
    return one ? "It is committed as it runs." : "They are committed as they run.";
  };
}

/**
 * askOf is what the window asks over a run the server refused: the writes of a connection that confirms them, with
 * those that have no WHERE said over them; elsewhere those alone.
 */
export function askOf(
  { statements, withoutWhere }: WritesNeedConfirming,
  words: RunWords,
  run: () => void,
): WriteAsk {
  const noteOf = ({ parameters, repeat }: StatementText) => (
    <>
      {repeat > 1 && (
        <span className="with-values text-quiet">runs {formatCount(repeat)} times, by its GO </span>
      )}
      {parameters.length > 0 && words.values && (
        <WithValues names={parameters} values={words.values} />
      )}
    </>
  );
  if (statements.length > 0) {
    return {
      title: words.title,
      confirmLabel: words.confirmLabel,
      lead: words.lead,
      statements: statements.map((s) => s.sql),
      notes: statements.map(noteOf),
      warning: withoutWhere.length > 0 && (
        <wa-callout variant="danger">
          <span slot="icon">
            <FontAwesomeIcon icon={faTriangleExclamation} />
          </span>
          {withoutWhere.map((write, i) => (
            <p key={i} className="confirm-no-where">
              <code className="mono">
                {verbOf(write).sql}
                {write.table && ` ${write.table}`}
              </code>{" "}
              has no WHERE: it {does(write)}.
            </p>
          ))}
        </wa-callout>
      ),
      run,
    };
  }
  const held = [
    ...new Map(
      withoutWhere.flatMap(({ statement }) =>
        statement ? [[statement.offset, statement] as const] : [],
      ),
    ).values(),
  ];
  const [first] = withoutWhere;
  const one = withoutWhere.length === 1 && first ? first : undefined;
  const verb = one && verbOf(one);
  return {
    danger: true,
    title: one
      ? one.everyRow
        ? `${verb!.title} every row of ${one.table}?`
        : `${verb!.title} with no WHERE?`
      : `Run ${countOf(held.length, words.unit)} with no WHERE?`,
    confirmLabel: one
      ? one.everyRow
        ? `${verb!.title} every row`
        : `${verb!.title} the rows`
      : held.length === 1
        ? "Run it"
        : "Run them",
    lead: one ? (
      <>
        This {verb!.sql} has no WHERE, so it {does(one)}.
      </>
    ) : (
      `Each of these updates or deletes every row ${withoutWhere.every((w) => w.everyRow) ? "of its table" : "its other words leave it"}:`
    ),
    statements: held.map((s) => s.sql),
    notes: held.map(noteOf),
    ends: words.ends(held.length === 1),
    run,
  };
}
