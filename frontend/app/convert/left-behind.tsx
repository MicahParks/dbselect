import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId, useState } from "react";

import type { ConversionPlan, ConversionRemainder } from "~/gen/dbselect/v1/convert_pb";
import { formatCount } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { kindsOf, plural, type Kind } from "./model";

/** remaindersOf is everything a plan leaves behind: what belongs to no table, then each table's own. */
export function remaindersOf(plan: ConversionPlan | undefined): ConversionRemainder[] {
  return plan ? [...plan.leftBehind, ...plan.tables.flatMap((t) => t.leftBehind)] : [];
}

function KindFold({ kind }: { kind: Kind }) {
  const [open, setOpen] = useState(false);
  const list = useId();
  // What has no name of its own is one line: the kind's count says how many there are.
  const said = new Set<string>();
  const items = kind.items.filter((item) => {
    if (item.name !== "") {
      return true;
    }
    const again = said.has(item.reason);
    said.add(item.reason);
    return !again;
  });
  return (
    <li className="convert-kind">
      <wa-button
        size="s"
        appearance="plain"
        className="data-fold"
        aria-expanded={open}
        aria-controls={open ? list : undefined}
        onClick={() => setOpen(!open)}
      >
        <span slot="start">
          <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
        </span>
        {plural(kind.kind, kind.items.length)}
      </wa-button>
      {open && (
        <ul id={list} className="convert-remainders enter">
          {items.map((item, i) => (
            <li key={i}>
              <span>
                <span className="mono">
                  {item.table !== "" && `${item.table}.`}
                  {item.name}
                </span>
                {item.reason !== "" && (
                  <span className="text-quiet">
                    {item.name !== "" && ": "}
                    {item.reason}
                  </span>
                )}
              </span>
              {item.source !== "" && (
                <SqlText text={item.source} label={`Source of ${item.name}`} />
              )}
            </li>
          ))}
        </ul>
      )}
    </li>
  );
}

/**
 * LeftBehind lists what the target does not get: a line a kind, each opening onto its items with the reason and
 * the source's own SQL, then what means something else in the target.
 */
export function LeftBehind({
  remainders,
  notes,
  none,
}: {
  remainders: readonly ConversionRemainder[];
  notes: readonly string[];
  /** none says that nothing is left behind, where there is a plan to say it of. */
  none: boolean;
}) {
  const kinds = kindsOf(remainders);
  return (
    <section className="data-part convert-left">
      <div className="section-head">
        <h2 className="eyebrow">Left behind</h2>
        <span className={remainders.length > 0 ? "chip chip-warning" : "chip"}>
          {formatCount(remainders.length)}
        </span>
      </div>
      {kinds.length > 0 && (
        <ul className="convert-kinds" aria-label="What is left behind">
          {kinds.map((kind) => (
            <KindFold key={kind.kind} kind={kind} />
          ))}
        </ul>
      )}
      {notes.length > 0 && (
        <ul className="data-notes convert-notes" aria-label="What changes meaning">
          {notes.map((note) => (
            <li key={note}>
              <span className="chip chip-warning">changes</span>
              <span>{note}</span>
            </li>
          ))}
        </ul>
      )}
      {kinds.length === 0 && notes.length === 0 && none && (
        <p className="stage-note">Everything in the checked tables comes along.</p>
      )}
    </section>
  );
}
