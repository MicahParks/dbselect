import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import {
  IndexAction,
  IndexFindingKind,
  IndexReportStep,
  IndexStatementForm,
  type IndexFinding,
  type IndexReport,
  type IndexReportProgress,
  type IndexStatement,
  type QueryStatistic,
  type ReportGap,
} from "~/gen/dbselect/v1/index_report_pb";
import { fileNameOf } from "~/lib/download";
import { engineName } from "~/lib/engine";
import { countOf, formatDuration } from "~/lib/text";

/** SectionId is a part of the report that lists findings. */
type SectionId = "invalid" | "unused" | "covered" | "keys" | "missing";

/** Section is a list of findings under one name. */
export interface Section {
  id: SectionId;
  title: string;
  /** none is what the section says with no finding. */
  none: string;
  findings: IndexFinding[];
}

const sectionOf: Record<IndexFindingKind, SectionId> = {
  [IndexFindingKind.UNSPECIFIED]: "unused",
  [IndexFindingKind.INVALID]: "invalid",
  [IndexFindingKind.UNUSED]: "unused",
  [IndexFindingKind.DUPLICATE]: "covered",
  [IndexFindingKind.REDUNDANT]: "covered",
  [IndexFindingKind.FOREIGN_KEY]: "keys",
  [IndexFindingKind.MISSING]: "missing",
};

/** keyOf names a finding across runs: what it is, of which index. */
export function keyOf(f: IndexFinding): string {
  return JSON.stringify([f.kind, f.schema, f.table, f.index]);
}

/** dayText is a day as a sentence says it: "3 March 2026". */
export function dayText(at: Timestamp): string {
  return timestampDate(at).toLocaleDateString(undefined, {
    day: "numeric",
    month: "long",
    year: "numeric",
  });
}

/** daysBetween is the whole days from one time to another. */
function daysBetween(from: Timestamp, to: Timestamp): number {
  return Math.max(0, Math.floor(Number(to.seconds - from.seconds) / 86_400));
}

/** ageText is how long the counters have counted, in whole days. */
export function ageText(from: Timestamp, to: Timestamp): string {
  const days = daysBetween(from, to);
  return days === 0 ? "less than a day" : countOf(days, "day");
}

/** cautionsOf is what holds a finding's statement back, and what else is known against it. */
export function cautionsOf(f: IndexFinding): string[] {
  return [f.held, ...f.cautions].filter((said) => said !== "");
}

/** sharedCautions are the ones every finding of a list has, which the list says once: none for a list of one. */
export function sharedCautions(findings: readonly IndexFinding[]): string[] {
  const [first, ...rest] = findings;
  return first === undefined || rest.length === 0
    ? []
    : cautionsOf(first).filter((said) => rest.every((f) => cautionsOf(f).includes(said)));
}

/** suggests is an engine that says itself which indexes it missed. */
function suggests(engine: Engine): boolean {
  return engine === Engine.SQLSERVER;
}

/**
 * sectionsOf are the report's lists, each of its findings that the filter and the hidden ones leave. A list the
 * engine keeps nothing for is left out, and an invalid index has a list only where there is one.
 */
export function sectionsOf(
  report: IndexReport,
  engine: Engine,
  shown: (f: IndexFinding) => boolean,
): Section[] {
  const lists: Record<SectionId, IndexFinding[]> = {
    invalid: [],
    unused: [],
    covered: [],
    keys: [],
    missing: [],
  };
  for (const f of report.findings) {
    lists[sectionOf[f.kind]].push(f);
  }
  const since = report.indexUse?.sinceTime;
  const all: (Omit<Section, "findings"> & { drawn: boolean })[] = [
    {
      id: "invalid",
      title: "Indexes no query can read",
      none: "",
      drawn: lists.invalid.length > 0,
    },
    {
      id: "unused",
      title: "Unused indexes",
      none: !report.indexUse?.read
        ? "What reads each index was not read, so none is called unused."
        : since
          ? `No index went unused since ${dayText(since)}.`
          : "Every index has been used.",
      drawn: report.indexUse?.kept === true,
    },
    {
      id: "covered",
      title: "Duplicate and redundant indexes",
      none: "No two indexes cover the same columns.",
      drawn: true,
    },
    {
      id: "keys",
      title: "Foreign keys without an index",
      none: "Every foreign key has an index.",
      drawn: true,
    },
    {
      id: "missing",
      title: "Missing indexes",
      none: report.gaps.some((g) => g.step === IndexReportStep.MISSING_INDEXES)
        ? "SQL Server's suggestions were not read."
        : "SQL Server suggests no index.",
      drawn: suggests(engine),
    },
  ];
  return all
    .filter((s) => s.drawn)
    .map(({ id, title, none }) => ({ id, title, none, findings: lists[id].filter(shown) }));
}

/** matches reports a finding that names what was typed: its table, its index, or a column. */
export function matches(f: IndexFinding, needle: string): boolean {
  const words = needle.trim().toLowerCase();
  return (
    words === "" ||
    [`${f.schema}.${f.table}`, f.index, f.coveringIndex, ...f.columns, ...f.foreignKeys]
      .join("\n")
      .toLowerCase()
      .includes(words)
  );
}

/** queryMatches reports a statement that names what was typed. */
export function queryMatches(q: QueryStatistic, needle: string): boolean {
  return q.query.toLowerCase().includes(needle.trim().toLowerCase());
}

/** statementOf is a finding's statement in the form asked for, or the plain one where it has none of that form. */
export function statementOf(f: IndexFinding, form: IndexStatementForm): IndexStatement | undefined {
  return f.statements.find((s) => s.form === form) ?? f.statements[0];
}

/** QuerySort is what the slowest statements are ordered by. */
export type QuerySort = "total" | "mean" | "calls";

/** Sort is the order of the slowest statements, and down for the largest first. */
export interface Sort {
  key: QuerySort;
  down: boolean;
}

export function sortedQueries(queries: readonly QueryStatistic[], sort: Sort): QueryStatistic[] {
  const by = (q: QueryStatistic) =>
    sort.key === "total" ? q.totalMillis : sort.key === "mean" ? q.meanMillis : Number(q.calls);
  return [...queries].sort((a, b) => (sort.down ? by(b) - by(a) : by(a) - by(b)));
}

/** queryKey names a statement in its list: a server may keep one under several logins. */
export function queryKey(q: QueryStatistic): string {
  return JSON.stringify([q.id, q.username, q.database]);
}

/** millisText is a statement's time, to a part of a millisecond where it takes less than ten. */
export function millisText(ms: number): string {
  if (ms >= 10) {
    return formatDuration(Math.round(ms));
  }
  return `${Number(ms.toPrecision(2))} ms`;
}

/** stepText says what a run is reading. */
export function stepText(progress: IndexReportProgress | undefined, schemas: number): string {
  switch (progress?.step) {
    case IndexReportStep.INDEX_USE:
      return "Reading index use…";
    case IndexReportStep.FOREIGN_KEYS:
      return "Reading foreign keys…";
    case IndexReportStep.MISSING_INDEXES:
      return "Reading the server's own suggestions…";
    case IndexReportStep.QUERIES:
      return "Reading query statistics…";
    case IndexReportStep.REPLICA:
      return `Reading index use on ${progress.replica}…`;
    default:
      return `Reading the indexes of ${countOf(schemas, "schema")}…`;
  }
}

const partNames: Partial<Record<IndexReportStep, string>> = {
  [IndexReportStep.INDEX_USE]: "Index use",
  [IndexReportStep.MISSING_INDEXES]: "Missing indexes",
  [IndexReportStep.QUERIES]: "Slow queries",
  [IndexReportStep.REPLICA]: "Index use",
};

/** gapTitle says which part was not read, and on which replica. */
export function gapTitle(gap: ReportGap): string {
  const part = partNames[gap.step] ?? "A part of the report";
  const plural = gap.step === IndexReportStep.INDEX_USE || gap.step === IndexReportStep.REPLICA;
  const where = gap.server === "" ? "" : ` on ${gap.server}`;
  return `${part}${where} ${plural || gap.step === IndexReportStep.UNSPECIFIED ? "was" : "were"} not read`;
}

/** formText is a way of writing the statements, as the menu names it. */
export function formText(form: IndexStatementForm, engine: Engine): string {
  switch (form) {
    case IndexStatementForm.CONCURRENTLY:
      return "Without blocking writes (CONCURRENTLY)";
    case IndexStatementForm.ONLINE:
      return "Without blocking writes (ONLINE)";
    case IndexStatementForm.HIDE:
      return `Hide before dropping (${engine === Engine.MARIADB ? "IGNORED" : "INVISIBLE"})`;
    default:
      return "In a transaction";
  }
}

/** formWhy is what a form costs or needs, for the file's head and the menu, empty for the plain one. */
export function formWhy(form: IndexStatementForm): string {
  switch (form) {
    case IndexStatementForm.CONCURRENTLY:
      return "CONCURRENTLY runs in no transaction: run each statement by itself.";
    case IndexStatementForm.ONLINE:
      return "ONLINE needs an edition that has it: SQL Server Enterprise or Azure SQL, or Oracle Enterprise.";
    case IndexStatementForm.HIDE:
      return "A hidden index is kept up to date and read by no query, so it comes back at once.";
    default:
      return "";
  }
}

/** Counts is what the checked findings come to. */
export interface Counts {
  creates: number;
  changes: number;
  drops: number;
}

export function countsOf(statements: readonly IndexStatement[]): Counts {
  const of = (action: IndexAction) => statements.filter((s) => s.action === action).length;
  return {
    creates: of(IndexAction.CREATE),
    changes: of(IndexAction.CHANGE),
    drops: of(IndexAction.DROP),
  };
}

/**
 * commented is text as comment lines, every one of them: a name or a statement may hold a line break, and what
 * follows it would be a statement of the file.
 */
export function commented(text: string): string {
  return text
    .split(/\r\n|[\n\r\u0085\u2028\u2029]/)
    .map((line) => `-- ${line}`.trimEnd())
    .join("\n");
}

/** evidence is why a finding is in the file, in a line. */
function evidence(f: IndexFinding, report: IndexReport): string {
  const table = `${f.schema}.${f.table}`;
  const since = report.indexUse?.sinceTime;
  switch (f.kind) {
    case IndexFindingKind.UNUSED:
      return f.lastUseTime
        ? `${f.index} on ${table}: not used since ${dayText(f.lastUseTime)}`
        : `${f.index} on ${table}: not used since the counters began${since ? `, ${dayText(since)}` : ""}`;
    case IndexFindingKind.DUPLICATE:
      return `${f.index} on ${table}: same definition as ${f.coveringIndex}`;
    case IndexFindingKind.REDUNDANT:
      return `${f.index} on ${table}: its columns are the start of ${f.coveringIndex}'s`;
    case IndexFindingKind.FOREIGN_KEY:
      return `${table} (${f.columns.join(", ")}): no index for ${f.foreignKeys.join(", ")}`;
    case IndexFindingKind.MISSING:
      return `${table} (${f.columns.join(", ")}): suggested by the server, untested`;
    default:
      return `${f.index} on ${table}: no query can read it`;
  }
}

/** Written is what a report's file is made of. */
export interface Written {
  /** connection names the database the report is of. */
  connection: string;
  report: IndexReport;
  findings: readonly IndexFinding[];
  form: IndexStatementForm;
  /** queries are the statements whose text the customer asked for in the file: no other's is in it. */
  queries: readonly QueryStatistic[];
}

/**
 * fileText is the checked findings as one SQL file: every CREATE before any DROP, so a drop never runs before the
 * index that takes its place is there, and each statement followed by what takes it back, as a comment. Statements
 * of the customer's own are comments too.
 */
export function fileText({ connection, report, findings, form, queries }: Written): string {
  const picked = findings.flatMap((finding) => {
    const statement = statementOf(finding, form);
    return statement ? [{ finding, statement }] : [];
  });
  const part = (action: IndexAction, title: string, back: string) => {
    const mine = picked.filter((p) => p.statement.action === action);
    return mine.length === 0
      ? []
      : [
          `-- ${title}`,
          ...mine.map(({ finding, statement }) =>
            [
              commented(evidence(finding, report)),
              statement.sql,
              commented(`${back}\n${statement.undo}`),
            ].join("\n"),
          ),
        ];
  };
  const read = report.readTime ? timestampDate(report.readTime).toISOString() : "";
  const forms = new Set(picked.map((p) => p.statement.form));
  const blocks = [
    commented(
      [
        `Index report of ${connection}`,
        `Read ${read}. dbSelect ran none of these statements.`,
        ...(forms.has(form) ? [formWhy(form)] : []),
      ]
        .filter((line) => line !== "")
        .join("\n"),
    ),
    ...part(IndexAction.CREATE, "Indexes to create", "To take it back:"),
    ...part(IndexAction.CHANGE, "Indexes to change", "To take it back:"),
    ...part(IndexAction.DROP, "Indexes to drop", "To bring it back:"),
    ...(queries.length === 0
      ? []
      : [
          "-- Slowest queries",
          ...queries.map((q) =>
            commented(
              `total ${millisText(q.totalMillis)}, mean ${millisText(q.meanMillis)}, ${countOf(Number(q.calls), "call")}\n${q.query}`,
            ),
          ),
        ]),
  ];
  return `${blocks.join("\n\n")}\n`;
}

/** fileName is the report's file's: its connection's name, and the day on this machine. */
export function fileName(connection: string, now: Date): string {
  const day = [now.getFullYear(), now.getMonth() + 1, now.getDate()]
    .map((n) => String(n).padStart(2, "0"))
    .join("-");
  return `index-report-${fileNameOf(connection, "database")}-${day}.sql`;
}

/** openedText is a slow statement as a query tab opens it: its kept run, else its text as the server gives it. */
export function openedText(q: QueryStatistic, engine: Engine, version: string): string {
  if (q.sample !== "") {
    return q.sample;
  }
  // PostgreSQL 16 plans a statement whose values are $1 and the like; an older one is refused, as any other.
  const major = Number(/\d+/.exec(version)?.[0] ?? 0);
  if (
    engine === Engine.POSTGRESQL &&
    major >= 16 &&
    /\$\d/.test(q.query) &&
    /^\s*(select|insert|update|delete|merge|with|values)\b/i.test(q.query)
  ) {
    return `EXPLAIN (GENERIC_PLAN) ${q.query}`;
  }
  return q.query;
}

/** noCounters is what is said of an engine that counts nothing, empty where it does. */
export function noCounters(report: IndexReport, engine: Engine): string {
  return report.indexUse?.kept === false
    ? `${engineName(engine)} keeps no counters, so unused indexes and slow queries are not reported.`
    : "";
}
