import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { useQuery } from "@tanstack/react-query";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import type { FileProblem, OpenFile } from "~/gen/dbselect/v1/files_pb";
import { RowProblem } from "~/gen/dbselect/v1/result_pb";
import { client } from "~/lib/api";
import { countOf, formatCount } from "~/lib/text";
import { ENCODINGS, fieldsText, kindOf, malformed, nameOf } from "./model";

/** percentRead is how much of a file is read, never all of it before it is. */
function percentRead(file: OpenFile): number {
  return file.size === 0n
    ? 0
    : Math.min(99, Math.floor(Number((file.readBytes * 100n) / file.size)));
}

/** lineOf is the line of the file a row begins on, which a header, an empty line, and a line break in a value move on. */
function lineOf(problem: FileProblem): string {
  return problem.line === 0n ? "" : `, line ${formatCount(problem.line)}`;
}

/**
 * ProblemsPanel lists a file's rows that are not as its others are, by what is wrong with them: each as the file has
 * it, and a way to it in the grid.
 */
export function ProblemsPanel({
  connectionId,
  table,
  file,
  shown,
  onGoTo,
}: {
  connectionId: string;
  table: string;
  file: OpenFile;
  shown: boolean;
  onGoTo: (row: number) => void;
}) {
  const bad = malformed(file);
  const list = useQuery({
    queryKey: ["fileProblems", connectionId, table, String(bad), String(file.modifyTime?.seconds)],
    queryFn: () => client.listFileProblems({ connectionId, table }),
    enabled: shown && bad > 0n && file.changed === "",
    placeholderData: (before) => before,
  });
  const encoding = nameOf(ENCODINGS, file.file?.csv?.encoding ?? "");
  const header = file.file?.csv?.header ?? true;
  const kinds = [
    { kind: RowProblem.LONG, title: "Too many fields", count: file.longRows },
    { kind: RowProblem.SHORT, title: "Too few fields", count: file.shortRows },
    {
      kind: RowProblem.UNREADABLE,
      title: `Bytes ${encoding} can't read`,
      count: file.unreadableRows,
    },
  ].filter((k) => k.count > 0n);
  const csv = kindOf(file) === "csv";
  if (bad === 0n) {
    return (
      <div className="pane-scroll">
        {file.done ? (
          <EmptyState icon={faCircleCheck} title="No problems found">
            {csv
              ? `Every row has ${countOf(file.fields, "field")}, and every byte reads as ${encoding}.`
              : "Every row was read, and nothing in it is worth a look."}
          </EmptyState>
        ) : (
          <p className="text-quiet">
            {file.error === ""
              ? `None so far. ${percentRead(file)}% of the file is read.`
              : `None in what was read of the file: ${file.error}.`}
          </p>
        )}
      </div>
    );
  }
  return (
    <div className="pane-scroll wa-stack wa-gap-l">
      {list.error && <ErrorCallout title="The rows were not read" error={list.error} />}
      {list.isPending && file.changed === "" && <Busy>Reading the rows…</Busy>}
      {kinds.map(({ kind, title, count }) => {
        const rows = list.data?.problems.filter((p) => p.kind === kind) ?? [];
        return (
          <section key={kind} className="wa-stack wa-gap-s">
            <header className="section-head">
              <h2 className="eyebrow">{title}</h2>
              <span className="chip chip-warning">
                {formatCount(count)}
                {file.done ? "" : "+"}
              </span>
            </header>
            <ul className="problems">
              {rows.map((p) => (
                <li key={String(p.row)} className="problem">
                  <span className="problem-what">
                    <strong>Row {formatCount(p.row)}</strong>
                    {lineOf(p)}
                    {kind !== RowProblem.UNREADABLE &&
                      `: ${fieldsText(p.fields, file.fields, header)}`}
                  </span>
                  <wa-button
                    size="s"
                    appearance="plain"
                    disabled={file.changed !== ""}
                    onClick={() => onGoTo(Number(p.row))}
                  >
                    Go to row<span className="wa-visually-hidden"> {formatCount(p.row)}</span>
                  </wa-button>
                  <pre className="problem-text" tabIndex={0} aria-label={`Row ${p.row} as written`}>
                    {p.text}
                  </pre>
                  {p.truncated && (
                    <span className="text-quiet problem-cut">
                      Cut at {formatCount(p.text.length)} characters.
                    </span>
                  )}
                </li>
              ))}
            </ul>
            {rows.length > 0 && count > BigInt(rows.length) && (
              <p className="text-quiet">and {formatCount(count - BigInt(rows.length))} more</p>
            )}
          </section>
        );
      })}
      {file.issues.map((issue) => {
        const rows = list.data?.problems.filter((p) => p.issue === issue.id) ?? [];
        return (
          <section key={issue.id} className="wa-stack wa-gap-s">
            <header className="section-head">
              <h2 className="eyebrow">{issue.title}</h2>
              <span className="chip chip-warning">
                {formatCount(issue.count)}
                {file.done ? "" : "+"}
              </span>
            </header>
            <p className="text-quiet problem-detail">{issue.detail}</p>
            <ul className="problems">
              {rows.map((p) => (
                <li key={`${p.row} ${p.column}`} className="problem">
                  <span className="problem-what">
                    <strong>Row {formatCount(p.row)}</strong>
                    {lineOf(p)}
                    {p.column !== "" && (
                      <>
                        , <span className="mono">{p.column}</span>
                      </>
                    )}
                  </span>
                  <wa-button
                    size="s"
                    appearance="plain"
                    disabled={file.changed !== ""}
                    onClick={() => onGoTo(Number(p.row))}
                  >
                    Go to row<span className="wa-visually-hidden"> {formatCount(p.row)}</span>
                  </wa-button>
                  {p.text !== "" && (
                    <pre
                      className="problem-text"
                      tabIndex={0}
                      aria-label={`Row ${p.row}${p.column && `, ${p.column}`} as the file has it`}
                    >
                      {p.text}
                    </pre>
                  )}
                </li>
              ))}
            </ul>
            {rows.length > 0 && issue.count > BigInt(rows.length) && (
              <p className="text-quiet">
                and {formatCount(issue.count - BigInt(rows.length))} more
              </p>
            )}
          </section>
        );
      })}
    </div>
  );
}
