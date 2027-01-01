import type { MessageInitShape } from "@bufbuild/protobuf";

import {
  ConversionChoice,
  ConversionIssue,
  type ConversionCheck,
  type ConversionFinding,
  type ConversionProof,
  type ConversionRemainder,
  type ConversionTable,
  type ConversionTableSpecSchema,
  type ConvertedTable,
} from "~/gen/dbselect/v1/convert_pb";
import { countOf, formatCount } from "~/lib/text";

export type TableSpec = MessageInitShape<typeof ConversionTableSpecSchema>;

/** ColumnEdit is what the customer chose of a column's plan; a field unset is the plan's to choose. */
export interface ColumnEdit {
  target?: string;
  type?: string;
  leftOut?: boolean;
  nullable?: boolean;
  answers?: Partial<Record<ConversionIssue, ConversionChoice>>;
}

/** TableEdit is what the customer chose of a table's plan, its columns by their source's names. */
export interface TableEdit {
  target?: string;
  where?: string;
  columns?: Readonly<Record<string, ColumnEdit>>;
}

/** Edits are every table's, by its source's name. */
export type Edits = Readonly<Record<string, TableEdit>>;

function columnSpecs(edit: TableEdit) {
  return Object.entries(edit.columns ?? {}).map(([source, c]) => ({
    source,
    target: c.target ?? "",
    type: c.type ?? "",
    leftOut: c.leftOut ?? false,
    nullable: c.nullable ?? false,
    answers: Object.entries(c.answers ?? {}).map(([issue, choice]) => ({
      issue: Number(issue) as ConversionIssue,
      choice,
    })),
  }));
}

/** specsOf are the tables a request names: the listed ones that are checked, each with what was chosen of it. */
export function specsOf(
  listed: readonly ConversionTable[],
  unchecked: readonly string[],
  edits: Edits,
): TableSpec[] {
  return listed
    .filter((t) => !unchecked.includes(t.source))
    .map((t) => {
      const edit = edits[t.source] ?? {};
      return {
        source: t.source,
        target: edit.target ?? "",
        where: edit.where ?? "",
        columns: columnSpecs(edit),
      };
    });
}

/** merged is the listed tables with those just planned in their places. */
export function merged(
  listed: readonly ConversionTable[],
  planned: readonly ConversionTable[],
): ConversionTable[] {
  const fresh = new Map(planned.map((t) => [t.source, t]));
  return listed.map((t) => fresh.get(t.source) ?? t);
}

/** editedColumn is the edits with one column's changed. */
export function editedColumn(
  edits: Edits,
  table: string,
  column: string,
  change: ColumnEdit,
): Edits {
  const edit = edits[table] ?? {};
  return {
    ...edits,
    [table]: {
      ...edit,
      columns: { ...edit.columns, [column]: { ...edit.columns?.[column], ...change } },
    },
  };
}

/** Answer is what was decided of a finding: one of its choices, the type that holds its values, or a nullable column. */
export type Answer = "null" | "fit" | "skip" | "type" | "nullable";

const CHOICES: Record<Exclude<Answer, "type" | "nullable">, ConversionChoice> = {
  null: ConversionChoice.NULL,
  fit: ConversionChoice.FIT,
  skip: ConversionChoice.SKIP,
};

/** choiceOf is an answer as the request names it, where it is one of a finding's choices. */
export function choiceOf(answer: Answer): ConversionChoice | undefined {
  return answer === "type" || answer === "nullable" ? undefined : CHOICES[answer];
}

function answerName(choice: ConversionChoice): Answer | undefined {
  return (Object.keys(CHOICES) as (keyof typeof CHOICES)[]).find((a) => CHOICES[a] === choice);
}

/** answerOf is what is decided of a finding, by the edits first and else as the check read the request. */
export function answerOf(edit: TableEdit | undefined, f: ConversionFinding): Answer | undefined {
  const column = edit?.columns?.[f.column];
  if (f.issue === ConversionIssue.NULL && column?.nullable) {
    return "nullable";
  }
  const chosen = column?.answers?.[f.issue] ?? f.chosen;
  return chosen === ConversionChoice.UNSPECIFIED ? undefined : answerName(chosen);
}

/** Option is one way out of a finding. */
export interface Option {
  answer: Answer;
  label: string;
}

/** optionsOf are the ways out of a finding that a select offers. */
export function optionsOf(f: ConversionFinding): Option[] {
  const options: Option[] = [];
  if (f.type !== "") {
    options.push({ answer: "type", label: `Use ${f.type}` });
  }
  if (f.issue === ConversionIssue.NULL && f.column !== "") {
    options.push({ answer: "nullable", label: "Let the column hold NULL" });
  }
  if (f.column === "") {
    return options;
  }
  for (const choice of f.choices) {
    if (choice === ConversionChoice.NULL) {
      options.push({ answer: "null", label: "Make them NULL" });
    } else if (choice === ConversionChoice.FIT) {
      options.push({
        answer: "fit",
        label:
          f.issue === ConversionIssue.ROUNDED
            ? "Round them"
            : f.issue === ConversionIssue.CHARACTER
              ? "Write ? for the character"
              : "Cut them to fit",
      });
    } else if (choice === ConversionChoice.SKIP) {
      options.push({ answer: "skip", label: "Leave these rows out" });
    }
  }
  return options;
}

/** keyed is a finding of a key's rows, which belongs to the table and not to one column's values. */
export function keyed(f: ConversionFinding): boolean {
  return f.issue === ConversionIssue.DUPLICATE || f.issue === ConversionIssue.ORPHAN;
}

/** findingText says what a column's values, or a key's rows, are that the target does not hold as they are. */
export function findingText(f: ConversionFinding, type: string, engine: string): string {
  const rows = countOf(Number(f.rows), "row holds", "rows hold");
  const like = f.example === "" ? "" : `, like ${f.example}`;
  switch (f.issue) {
    case ConversionIssue.TOO_LONG:
      return `${rows} text longer than ${type} keeps: the longest is ${countOf(f.longest, "character")}${like}.`;
    case ConversionIssue.OUT_OF_RANGE:
      return `${rows} a value out of the range of ${type}${like}.`;
    case ConversionIssue.ROUNDED:
      return `${rows} more digits than ${type} keeps${like}.`;
    case ConversionIssue.UNREADABLE:
      return `${rows} ${f.example === "" ? "a value" : f.example}, which ${type} in ${engine} cannot hold.`;
    case ConversionIssue.CHARACTER:
      return `${rows} a character ${engine} cannot write here${like}.`;
    case ConversionIssue.NULL:
      return `${rows} NULL, and the column takes none.`;
    case ConversionIssue.EMPTY:
      return `${rows} empty text, which ${engine} keeps as NULL.`;
    case ConversionIssue.REPEATED_NAME:
      return `${rows} a name twice in one object, and ${type} keeps one of them${like}.`;
    case ConversionIssue.DUPLICATE:
      return `${countOf(Number(f.rows), "row")} of the key ${f.name} ${f.rows === 1n ? "is" : "are"} the same as another to ${engine}${like}.`;
    case ConversionIssue.ORPHAN:
      return `${countOf(Number(f.rows), "row")} of the foreign key ${f.name} ${f.rows === 1n ? "references" : "reference"} no row${like}.`;
  }
  return `${rows} what ${type} does not${like}.`;
}

/** undecided are a check's findings that must be decided before the conversion runs and are not. */
export function undecided(
  check: ConversionCheck | undefined,
  edit: TableEdit | undefined,
): ConversionFinding[] {
  return (check?.findings ?? []).filter((f) => f.blocking && answerOf(edit, f) === undefined);
}

/** toDecide counts what stands between a table and its conversion: its plan's problems and its values' findings. */
export function toDecide(
  table: ConversionTable,
  check: ConversionCheck | undefined,
  edit: TableEdit | undefined,
): number {
  return table.problems.length + undecided(check, edit).length;
}

/** approximately is an estimate of rows as a sentence has it. */
export function approximately(rows: number): string {
  return rows < 0 ? "" : `about ${countOf(Math.round(rows), "row")}`;
}

/** Kind is the remainders of one kind, as one line counts them. */
export interface Kind {
  kind: string;
  items: ConversionRemainder[];
}

/** kindsOf groups what is left behind by its kind, in the order each kind is first met. */
export function kindsOf(remainders: readonly ConversionRemainder[]): Kind[] {
  const kinds = new Map<string, ConversionRemainder[]>();
  for (const r of remainders) {
    const kind = r.kind || "object";
    kinds.set(kind, [...(kinds.get(kind) ?? []), r]);
  }
  return [...kinds].map(([kind, items]) => ({ kind, items }));
}

/** plural is a kind's name for several: an index is indexes, a key is keys. A kind that is many already is itself. */
export function plural(kind: string, count: number): string {
  if (/[^s]s$/.test(kind)) {
    return count === 1
      ? `${kind.charAt(0).toUpperCase()}${kind.slice(1)}`
      : `${formatCount(count)} ${kind}`;
  }
  if (count === 1) {
    return `1 ${kind}`;
  }
  const many = /(x|s|ch|sh)$/.test(kind)
    ? `${kind}es`
    : /[^aeiou]y$/.test(kind)
      ? `${kind.slice(0, -1)}ies`
      : `${kind}s`;
  return `${formatCount(count)} ${many}`;
}

/** made reports a table the conversion made whole. */
export function made(t: ConvertedTable | undefined): t is ConvertedTable {
  return t !== undefined && t.created && t.error === "";
}

const CHANGES: Partial<Record<ConversionChoice, string>> = {
  [ConversionChoice.NULL]: "made NULL",
  [ConversionChoice.FIT]: "made to fit",
};

/** changedText says what the plan's choices did to a table's values and rows: "14 made NULL, 2 rows left out". */
export function changedText(tables: readonly ConvertedTable[]): string {
  const counts = new Map<string, bigint>();
  let skipped = 0n;
  for (const t of tables) {
    skipped += t.skipped;
    for (const c of t.changed) {
      const how = CHANGES[c.choice];
      if (how) {
        counts.set(how, (counts.get(how) ?? 0n) + c.values);
      }
    }
  }
  const parts = [...counts].filter(([, n]) => n > 0n).map(([how, n]) => `${formatCount(n)} ${how}`);
  if (skipped > 0n) {
    parts.push(`${countOf(Number(skipped), "row")} left out`);
  }
  return parts.join(", ");
}

/** Verdict is what a proof's head says of a conversion that was compared, and whether that is good news. */
export interface Verdict {
  title: string;
  good: boolean;
}

/**
 * verdictOf says what a compare proved. Every row arrived only where every planned table was converted and each
 * one's two sides are the same; the rows left out as was chosen are said beside it, since they did not arrive.
 */
export function verdictOf(
  planned: number,
  converted: readonly (ConvertedTable | undefined)[],
  proofs: readonly ConversionProof[],
): Verdict {
  const whole = converted.filter(made);
  const differ = proofs.filter((p) => p.error === "" && !p.same).length;
  const unread = proofs.filter((p) => p.error !== "").length + (whole.length - proofs.length);
  const missing = planned - whole.length;
  if (differ > 0) {
    return { title: countOf(differ, "table differs", "tables differ"), good: false };
  }
  if (unread > 0) {
    return { title: `${countOf(unread, "table was", "tables were")} not compared`, good: false };
  }
  if (missing > 0) {
    return {
      title: `${formatCount(missing)} of ${countOf(planned, "table")} ${missing === 1 ? "was" : "were"} not converted`,
      good: false,
    };
  }
  const skipped = whole.reduce((sum, t) => sum + t.skipped, 0n);
  return {
    title:
      skipped > 0n
        ? `Every row arrived but the ${formatCount(skipped)} left out as chosen`
        : "Every row arrived",
    good: true,
  };
}
