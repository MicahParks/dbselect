import { useMemo } from "react";

import type { RowChip } from "~/grid/meta-grid";
import type { tableChanges } from "~/table/structure";
import { formatCount } from "~/lib/text";
import { isLoud, touchedCount, touchedName } from "./model";
import type { Shown } from "./touched-block";
import { type Touched, useDependents } from "./use-dependents";

/** useTableDependents asks what uses what a table's pending changes drop or retype, each by the change's own key. */
export function useTableDependents(
  schema: string,
  name: string,
  planned: ReturnType<typeof tableChanges>,
): Touched {
  const changes = useMemo(
    () => [
      {
        change: {
          case: "alterTable" as const,
          value: { name, changes: planned.map((p) => p.change) },
        },
      },
    ],
    [name, planned],
  );
  const touched = useDependents(schema, changes, (c) => planned[c.part]?.key ?? "");
  const pending = new Set(planned.map((p) => p.key));
  return { ...touched, all: touched.all.filter((t) => pending.has(t.key)) };
}

/** rowChips are the chips of a listing's rows by the key of the change each stages, which open the block. */
export function rowChips(touched: Touched, shown: Shown): ReadonlyMap<string, RowChip> {
  const chips = new Map<string, RowChip>();
  for (const { key, change } of touched.all) {
    const touches = touched.all.filter((t) => t.key === key);
    const count = touchedCount(touches);
    if (count > 0) {
      chips.set(key, {
        text: `used by ${formatCount(count)}`,
        name: `used by ${formatCount(count)}: ${touchedName(change)}`,
        danger: isLoud(touches),
        run: shown.show,
      });
    }
  }
  return chips;
}
