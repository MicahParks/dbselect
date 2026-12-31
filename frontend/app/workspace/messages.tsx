import { utf16Index } from "~/lib/text";
import { statementSql, type QueryRun } from "./runs";

/**
 * Messages are what a script's commands said, in their order: each with its line, its text, and what it did, or why
 * it did nothing here.
 */
export function Messages({ run }: { run: QueryRun }) {
  return (
    <ol className="run-messages">
      {run.said.map((s) => (
        <li key={s.offset} className={s.passed ? "run-message run-message-passed" : "run-message"}>
          {/* A selection's lines are not the editor's. */}
          {run.offset === 0 && (
            <span className="run-message-line mono text-quiet">
              <span className="wa-visually-hidden">line </span>
              {run.sql.slice(0, utf16Index(run.sql, s.offset)).split("\n").length}
            </span>
          )}
          <span className="run-message-said">
            <code>{statementSql(run, s).trim()}</code>
            <span>{s.text}</span>
          </span>
        </li>
      ))}
    </ol>
  );
}
