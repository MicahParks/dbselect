import { formatCount } from "~/lib/text";
import type { ResultRun, StatementRun } from "./runs";

/** ResultView is one tab of a run's results: a statement, or one of its result sets where it returns several. */
export interface ResultView {
  statement: StatementRun;
  /** result is the view's result set; a statement that returned none, and a failure of one of several, have none. */
  result?: ResultRun;
  /** key names the view's tab. A statement's first keeps the statement's, so a second result set arriving keeps the tab chosen. */
  key: string;
  /** number is the tab's: the statement's, then the result set's where the statement returns several, as "2.1". */
  number: string;
  /** several is a view of a statement with more than one result set. */
  several: boolean;
  status: "running" | "done" | "failed";
  /** rowCount is the result set's rows: its count once done, else the rows that came so far. */
  rowCount: bigint;
  /** capped is a count of the rows read, where the result set has more that were not. */
  capped: boolean;
}

/** resultViews is a tab for each statement that returned one result set or none, and one for each result set of the rest. */
export function resultViews(statements: StatementRun[]): ResultView[] {
  return statements.flatMap((s): ResultView[] => {
    const n = `${s.index + 1}`;
    if (s.results.length <= 1) {
      const result = s.results[0];
      return [
        {
          statement: s,
          result,
          key: `s${s.index}`,
          number: n,
          several: false,
          status: s.status,
          rowCount: result ? count(result) : 0n,
          capped: result?.capped ?? false,
        },
      ];
    }
    const views = s.results.map((r, i): ResultView => ({
      statement: s,
      result: r,
      key: i === 0 ? `s${s.index}` : `s${s.index}r${r.result}`,
      number: `${n}.${r.result + 1}`,
      several: true,
      status: r.done || s.status !== "running" ? "done" : "running",
      rowCount: count(r),
      capped: r.capped,
    }));
    if (s.status === "failed") {
      // The error is the result set's it stopped, else one more after them all.
      const last = views.at(-1)!;
      if (!last.result!.done) {
        views[views.length - 1] = {
          ...last,
          result: undefined,
          status: "failed",
          rowCount: 0n,
          capped: false,
        };
      } else {
        views.push({
          statement: s,
          key: `s${s.index}f`,
          number: `${n}.${s.results.length + 1}`,
          several: true,
          status: "failed",
          rowCount: 0n,
          capped: false,
        });
      }
    }
    return views;
  });
}

function count(r: ResultRun): bigint {
  return r.done ? r.rowCount : BigInt(r.kept);
}

/** rowsText counts a result's rows in words: "1 row", "10,000+ rows" where more were not read. */
export function rowsText(view: Pick<ResultView, "rowCount" | "capped">): string {
  const one = view.rowCount === 1n && !view.capped;
  return `${formatCount(view.rowCount)}${view.capped ? "+" : ""} ${one ? "row" : "rows"}`;
}

/** numbered names a statement by its index, in the unit the editor runs: "Statement 2", "Command 3". */
export function numbered(unit: string, index: number): string {
  return `${unit[0]!.toUpperCase()}${unit.slice(1)} ${index + 1}`;
}
