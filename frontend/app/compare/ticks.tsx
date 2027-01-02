import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faFilterSlash } from "@fortawesome/sharp-solid-svg-icons/faFilterSlash";
import { faSquare } from "@fortawesome/sharp-solid-svg-icons/faSquare";
import { faSquareCheck } from "@fortawesome/sharp-solid-svg-icons/faSquareCheck";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { useMemo, useState } from "react";

import { EmptyState } from "~/components/feedback";
import { FilterField } from "~/components/filter-field";
import type { Command } from "~/components/palette";
import type { ToolbarItem } from "~/components/toolbar";
import type { CompareUses } from "~/dependencies/difference-uses";
import type { SchemaDifference } from "~/gen/dbselect/v1/schema_compare_pb";
import type { Judged } from "~/impact/impact";
import { countOf } from "~/lib/text";
import { GroupItem } from "./group-item";
import { appliable, chosen, type Group, grouped, matching, type Overrides, setAll } from "./model";

/**
 * kept holds each compare's turned boxes while the window is open, by its place: a visit to another tab keeps
 * them, as it keeps a table's pending changes. In memory alone.
 */
const kept = new Map<string, Overrides>();

/** Ticks are a compare's differences, which of them are ticked, and the filter over them. */
export interface Ticks {
  differences: SchemaDifference[];
  overrides: Overrides;
  turn: (next: Overrides) => void;
  needle: string;
  setNeedle: (needle: string) => void;
  groups: Group[];
  /** picked are the ticked differences, and able how many could be. */
  picked: SchemaDifference[];
  able: number;
  /** checkAll ticks what is shown but for what drops or may lose data, and that too where drops is true. */
  checkAll: (drops: boolean) => void;
  checkNone: () => void;
}

/** useTicks keeps the ticks of the compare at a place, its filter starting on a text. */
export function useTicks(place: string, differences: SchemaDifference[], from = ""): Ticks {
  const [overrides, setOverrides] = useState<Overrides>(() => kept.get(place) ?? {});
  const turn = (next: Overrides) => {
    kept.set(place, next);
    setOverrides(next);
  };
  const [needle, setNeedle] = useState(from);
  const shown = useMemo(() => matching(differences, needle), [differences, needle]);
  return {
    differences,
    overrides,
    turn,
    needle,
    setNeedle,
    groups: useMemo(() => grouped(shown), [shown]),
    picked: useMemo(() => chosen(differences, overrides), [differences, overrides]),
    able: differences.filter(appliable).length,
    checkAll: (drops) => turn(setAll(shown, overrides, true, !drops)),
    checkNone: () => turn(setAll(shown, overrides, false)),
  };
}

/** tickTools are a toolbar's filter, the ways to tick many boxes at once, and the way to compare again. */
export function tickTools(
  { needle, setNeedle, checkAll, checkNone }: Ticks,
  {
    disabled,
    comparing,
    again,
  }: { disabled: boolean; comparing: boolean; again: { why: string; run: () => void } },
): ToolbarItem[] {
  const filtered = needle.trim() !== "";
  return [
    {
      id: "filter",
      grow: true,
      basis: 9,
      slot: (
        <FilterField
          label="Filter the differences"
          placeholder="Filter by table, column, or type…"
          value={needle}
          onChange={setNeedle}
        />
      ),
    },
    {
      id: "all",
      label: "Check all",
      icon: faSquareCheck,
      why: `Every difference${filtered ? " shown" : ""} that drops nothing and loses no data`,
      disabled,
      onSelect: () => checkAll(false),
    },
    {
      id: "none",
      label: "Check none",
      icon: faSquare,
      why: filtered ? "Untick every difference shown" : "Untick every difference",
      disabled,
      onSelect: checkNone,
    },
    {
      id: "again",
      label: "Compare again",
      icon: faArrowsRotate,
      why: again.why,
      loading: comparing,
      disabled,
      onSelect: again.run,
    },
    {
      id: "drops",
      label: "Check drops too",
      icon: faTriangleExclamation,
      place: "more",
      why: "Everything dbSelect can apply, what drops or may lose data included",
      disabled,
      onSelect: () => checkAll(true),
    },
  ];
}

/** tickCommands are the same, for the command palette. */
export function tickCommands({ checkAll, checkNone }: Ticks): Command[] {
  return [
    {
      id: "compare:all",
      group: "This compare",
      label: "Check all",
      icon: faSquareCheck,
      keywords: "tick select all",
      run: () => checkAll(false),
    },
    {
      id: "compare:none",
      group: "This compare",
      label: "Check none",
      icon: faSquare,
      keywords: "untick clear select none",
      run: checkNone,
    },
  ];
}

/** NO_IMPACTS is for a compare of files, where no table is there to be locked. */
const NO_IMPACTS: ReadonlyMap<string, Judged> = new Map();

/** TickList is every difference under its object with a box, or that the filter finds none. */
export function TickList({
  ticks,
  uses,
  impacts = NO_IMPACTS,
  disabled,
}: {
  ticks: Ticks;
  uses?: CompareUses;
  impacts?: ReadonlyMap<string, Judged>;
  disabled: boolean;
}) {
  const { differences, groups, needle, setNeedle, overrides, turn } = ticks;
  return groups.length === 0 ? (
    <EmptyState
      icon={faFilterSlash}
      title="No difference matches"
      actions={
        <wa-button appearance="outlined" onClick={() => setNeedle("")}>
          Clear the filter
        </wa-button>
      }
    >
      None of the {countOf(differences.length, "difference")} names “{needle.trim()}”.
    </EmptyState>
  ) : (
    <ul className="diff-list" aria-label="Differences">
      {groups.map((group) => (
        <GroupItem
          key={group.key}
          group={group}
          overrides={overrides}
          uses={uses}
          impacts={impacts}
          disabled={disabled}
          onTurn={turn}
        />
      ))}
    </ul>
  );
}

/** Ticked counts the checked at a toolbar's end. */
export function Ticked({ ticks }: { ticks: Ticks }) {
  return (
    <span role="status">
      {ticks.picked.length} of {ticks.able} checked
    </span>
  );
}
