import { create, isFieldSet, type MessageInitShape } from "@bufbuild/protobuf";

import {
  Blocking,
  type ChangeImpact,
  type TableImpact,
  TableImpactSchema,
  TableWork,
} from "~/gen/dbselect/v1/change_impact_pb";
import type { AssessSchemaChangesResponse } from "~/gen/dbselect/v1/dbselect_service_pb";
import {
  type SchemaChange,
  SchemaChangeSchema,
  TableChangesSchema,
} from "~/gen/dbselect/v1/schema_compare_pb";
import type { TableChangeSchema } from "~/gen/dbselect/v1/table_change_pb";
import { formatBytes, formatCount } from "~/lib/text";

/**
 * Level is how loud a change's impact is: an alarm blocks a table for a time that grows with it, a quiet one does
 * the same work on a small table or blocks nothing, and unknown is one no rule covers. A harmless one says nothing.
 */
type Level = "alarm" | "unknown" | "quiet" | "none";

function levelOf(table: TableImpact, change: ChangeImpact): Level {
  if (change.blocking === Blocking.UNSPECIFIED || change.work === TableWork.UNSPECIFIED) {
    return "unknown";
  }
  if (change.work === TableWork.NONE) {
    return "none";
  }
  return change.blocking === Blocking.NONE || table.small ? "quiet" : "alarm";
}

/** Judged is one change with the table it is made to and how loud it is. */
export interface Judged {
  table: TableImpact;
  change: ChangeImpact;
  level: Level;
}

/** judged are a response's changes, in the order they run. */
export function judged(response: AssessSchemaChangesResponse | undefined): Judged[] {
  return (response?.tables ?? []).flatMap((table) =>
    table.changes.map((change) => ({ table, change, level: levelOf(table, change) })),
  );
}

export function alarms(all: readonly Judged[]): Judged[] {
  return all.filter((j) => j.level === "alarm");
}

const loudness: Record<Level, number> = { none: 0, quiet: 1, unknown: 2, alarm: 3 };

/** loudest is, for each change asked about by its place in the request, the loudest of the steps it is made in. */
export function loudest(all: readonly Judged[]): Map<number, Judged> {
  const out = new Map<number, Judged>();
  for (const j of all) {
    const had = out.get(j.change.changeIndex);
    if (!had || loudness[j.level] > loudness[had.level]) {
      out.set(j.change.changeIndex, j);
    }
  }
  return out;
}

/** blocks is what the changes block at the worst, as words: "reads and writes", or "writes". */
export function blocks(all: readonly Judged[]): string {
  return all.some((j) => j.change.blocking === Blocking.READS_AND_WRITES)
    ? "reads and writes"
    : "writes";
}

const millions = new Intl.NumberFormat("en-US", {
  notation: "compact",
  compactDisplay: "long",
  maximumFractionDigits: 1,
});

/** sizeOf is a table's size as its database estimates it: "about 48.2 million rows, 9.1 GB", or that none is known. */
export function sizeOf(table: TableImpact): string {
  const has = (field: keyof typeof TableImpactSchema.field) =>
    isFieldSet(table, TableImpactSchema.field[field]);
  const rows = Math.round(table.estimatedRows);
  const parts = [
    ...(has("estimatedRows")
      ? [
          `about ${rows >= 1e6 ? millions.format(rows) : formatCount(rows)} ${rows === 1 ? "row" : "rows"}`,
        ]
      : []),
    ...(has("sizeBytes") ? [formatBytes(table.sizeBytes)] : []),
  ];
  if (parts.length > 0) {
    return parts.join(", ");
  }
  return has("fileSizeBytes")
    ? `in a file of ${formatBytes(table.fileSizeBytes)}`
    : "size not known";
}

/** shortSize is the size alone, for a chip: its bytes, or nothing where they are not known. */
export function shortSize(table: TableImpact): string {
  const bytes = table.sizeBytes || table.fileSizeBytes;
  return bytes > 0n ? formatBytes(bytes) : "";
}

const meanwhile: Record<TableWork, string> = {
  [TableWork.UNSPECIFIED]: "",
  [TableWork.NONE]: "",
  [TableWork.SCAN]: "while it checks every row",
  [TableWork.INDEX]: "while it builds the index",
  [TableWork.REWRITE]: "while it rewrites the table",
};

const works: Record<TableWork, string> = {
  [TableWork.UNSPECIFIED]: "",
  [TableWork.NONE]: "Changes the catalog",
  [TableWork.SCAN]: "Checks every row",
  [TableWork.INDEX]: "Builds an index",
  [TableWork.REWRITE]: "Rewrites the table",
};

/** lineOf is an impact in words: what it blocks, said loud, then what it does meanwhile. */
export function lineOf({ change, level }: Judged): { loud: string; rest: string } {
  const what = change.blocking === Blocking.READS_AND_WRITES ? "reads and writes" : "writes";
  switch (level) {
    case "alarm":
      return { loud: `Blocks ${what}`, rest: ` ${meanwhile[change.work]}` };
    case "quiet":
      return {
        loud: "",
        rest:
          change.blocking === Blocking.NONE
            ? `${works[change.work]} as others read and write`
            : `${works[change.work]}, blocking ${what}`,
      };
    case "unknown":
      return { loud: "Not known.", rest: "" };
    case "none":
      return { loud: "", rest: "" };
  }
}

/** workOf is what a change does to its table, for a list of what blocks it: "rewrites the table". */
function workOf(change: ChangeImpact): string {
  const words = works[change.work];
  return words.charAt(0).toLowerCase() + words.slice(1);
}

/** blockedFact names a change that blocks its table, with the table and its size where changes are to several. */
export function blockedFact(item: Judged, named: boolean): string {
  const { table, change } = item;
  if (!named) {
    return `${change.change}: ${workOf(change)}`;
  }
  const size = shortSize(table);
  return `${table.name}: ${change.change} blocks ${blocks([item])}${size && ` · ${size}`}`;
}

/** altering is a table's changes as a schema's, which is how they are assessed. */
export function altering(
  table: string,
  changes: readonly MessageInitShape<typeof TableChangeSchema>[],
): SchemaChange[] {
  return changes.map((change) =>
    create(SchemaChangeSchema, {
      change: {
        case: "alterTable",
        value: create(TableChangesSchema, { name: table, changes: [change] }),
      },
    }),
  );
}
