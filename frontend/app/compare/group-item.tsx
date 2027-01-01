import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { faArrowRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRight";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faHand } from "@fortawesome/sharp-solid-svg-icons/faHand";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId, useState } from "react";

import { type CompareUses, DifferenceUses } from "~/dependencies/difference-uses";
import { DifferenceAction, type SchemaDifference } from "~/gen/dbselect/v1/schema_compare_pb";
import { blocks, type Judged } from "~/impact/impact";
import { countOf } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { Mark, type MarkAction } from "./mark";
import {
  actionWord,
  all,
  appliable,
  inline,
  isChecked,
  kindWord,
  partOf,
  remakes,
  setAll,
  ticked,
  type Group,
  type Overrides,
} from "./model";

const marks: Record<DifferenceAction, MarkAction> = {
  [DifferenceAction.UNSPECIFIED]: "change",
  [DifferenceAction.ADD]: "add",
  [DifferenceAction.CHANGE]: "change",
  [DifferenceAction.DROP]: "drop",
  [DifferenceAction.RENAME]: "rename",
};

/**
 * GroupItem is one object's differences. The object's own, a table to make or to drop, is a row, and so is the
 * one change of an object, a view's query: its mark is the object's. Anything else sits under the object, since
 * a part added or dropped beside the object's name would read as the object's own: under the object's own
 * difference, or under a box that ticks its parts together and never ticks a drop.
 */
export function GroupItem({
  group,
  overrides,
  uses,
  impacts,
  disabled,
  onTurn,
}: {
  group: Group;
  overrides: Overrides;
  /** uses is what uses what the differences drop or retype, unset where there is no database to ask. */
  uses?: CompareUses;
  /** impacts are what the ticked differences lock and rewrite, by difference. */
  impacts: ReadonlyMap<string, Judged>;
  disabled: boolean;
  onTurn: (next: Overrides) => void;
}) {
  const members = all(group);
  const row = (d: SchemaDifference, lone: boolean) => (
    <Row
      difference={d}
      lone={lone}
      checked={isChecked(d, overrides)}
      uses={uses}
      impact={impacts.get(d.id)}
      disabled={disabled}
      onToggle={(on) => onTurn({ ...overrides, [d.id]: on })}
    />
  );
  const [only] = members;
  if (
    members.length === 1 &&
    only &&
    (only.part === "" || only.action === DifferenceAction.CHANGE)
  ) {
    return <li className="diff-group">{row(only, true)}</li>;
  }
  const state = ticked(group.parts, overrides);
  const name = `${kindWord(group.kind)} ${group.object}`;
  return (
    <li className="diff-group">
      {group.own ? (
        row(group.own, true)
      ) : (
        <div className="diff diff-head">
          <wa-checkbox
            size="s"
            checked={state === "all"}
            indeterminate={state === "some"}
            disabled={disabled || state === "off"}
            onInput={(e) => {
              // The box ticks what is safe; with that ticked already, it unticks them all.
              const safe = setAll(group.parts, overrides, true, true);
              const next =
                state === "all" || ticked(group.parts, safe) === state
                  ? setAll(group.parts, overrides, false)
                  : safe;
              const now = ticked(group.parts, next);
              const box = e.target as WaCheckbox;
              box.checked = now === "all";
              box.indeterminate = now === "some";
              onTurn(next);
            }}
          >
            <span className="diff-name">
              <Mark action="change" />
              <span className="wa-visually-hidden">Every change of </span>
              <span className="diff-kind">{kindWord(group.kind)}</span>{" "}
              <span className="diff-object mono">{group.object}</span>
            </span>
          </wa-checkbox>
          <span className="diff-text text-quiet">{countOf(group.parts.length, "difference")}</span>
        </div>
      )}
      <ul className="diff-parts" aria-label={`Differences of ${name}`}>
        {group.parts.map((d) => (
          <li key={d.id}>{row(d, false)}</li>
        ))}
      </ul>
    </li>
  );
}

/**
 * Row is one difference: its box, what it does to what, each side's text where it is short, and what marks it,
 * a drop, a loss of data, or a change dbSelect leaves to the customer, with the reason.
 */
function Row({
  difference: d,
  lone,
  checked,
  uses,
  impact,
  disabled,
  onToggle,
}: {
  difference: SchemaDifference;
  /** lone is a row that names its object: the object's own difference, or the only one it has. */
  lone: boolean;
  checked: boolean;
  uses?: CompareUses;
  impact: Judged | undefined;
  disabled: boolean;
  onToggle: (on: boolean) => void;
}) {
  const [open, setOpen] = useState(false);
  const detail = useId();
  const able = appliable(d);
  const part = partOf(d.part);
  const object = kindWord(d.objectKind);
  const short = inline(d);
  const whole = d.part === "";
  const both = d.sourceText !== "" && d.targetText !== "";
  return (
    <div className="diff" data-action={marks[d.action]} data-off={able ? undefined : "true"}>
      <wa-checkbox
        size="s"
        checked={checked}
        disabled={disabled || !able}
        onInput={(e) => onToggle((e.target as WaCheckbox).checked)}
      >
        <span className="diff-name">
          <Mark action={marks[d.action]} />
          <span className="wa-visually-hidden">{actionWord(d.action)} </span>
          <span className="diff-kind">{lone ? object : part.kind}</span>{" "}
          <span className="diff-object mono">{lone ? d.object : part.name}</span>
          {lone && !whole && <span className="diff-part mono"> {d.part}</span>}
          {!lone && (
            <span className="wa-visually-hidden">
              {" "}
              of {object} {d.object}
            </span>
          )}
        </span>
      </wa-checkbox>
      {short ? (
        <Texts difference={d} />
      ) : (
        <wa-button
          size="s"
          appearance="plain"
          className="diff-more"
          aria-expanded={open}
          aria-controls={open ? detail : undefined}
          onClick={() => setOpen(!open)}
        >
          <span slot="start">
            <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
          </span>
          {open ? "Hide" : "Show"} {both ? "both" : "it"}
          <span className="wa-visually-hidden">
            {both ? " sides of " : ": "}
            {d.part || d.object}
          </span>
        </wa-button>
      )}
      {whole && d.action === DifferenceAction.ADD && (
        <span className="diff-text text-quiet">create</span>
      )}
      {remakes(d) && (
        <span className="diff-text text-quiet">dropped and made again, its grants put back</span>
      )}
      {d.without.length > 0 && (
        <span className="chip chip-warning chip-name">without {d.without.join(", ")}</span>
      )}
      {d.destructive && (
        <span className="chip chip-danger">
          {d.action === DifferenceAction.DROP ? "drop" : "may lose data"}
        </span>
      )}
      {uses && <DifferenceUses uses={uses} id={d.id} />}
      {impact?.level === "alarm" && (
        <span className="chip chip-danger">blocks {blocks([impact])}</span>
      )}
      {impact?.level === "unknown" && <span className="chip">locks not known</span>}
      {!able && (
        <span className="diff-reason">
          <span className="chip">
            <FontAwesomeIcon icon={faHand} /> by hand
          </span>
          {d.reason}
        </span>
      )}
      {!short && open && (
        <div id={detail} className="diff-detail enter">
          {d.targetText !== "" && <Whole title="The target has" text={d.targetText} />}
          {d.sourceText !== "" && <Whole title="The source has" text={d.sourceText} />}
        </div>
      )}
    </div>
  );
}

/** Texts are a difference's two sides on its row: what the target has, and what the source's makes it. */
function Texts({ difference: d }: { difference: SchemaDifference }) {
  if (d.sourceText === "" && d.targetText === "") {
    return null;
  }
  if (d.sourceText === "" || d.targetText === "") {
    return <span className="diff-text mono">{d.sourceText || d.targetText}</span>;
  }
  return (
    <span className="diff-text mono">
      <span className="diff-was">{d.targetText}</span>
      <FontAwesomeIcon icon={faArrowRight} className="diff-arrow" />
      <span className="wa-visually-hidden"> becomes </span>
      <span>{d.sourceText}</span>
    </span>
  );
}

/** Whole is one side's text too long for a row: a view's query, a trigger's statement. */
function Whole({ title, text }: { title: string; text: string }) {
  return (
    <div className="diff-side">
      <span className="eyebrow">{title}</span>
      <SqlText text={text} />
    </div>
  );
}
