import type { IconDefinition } from "@fortawesome/sharp-solid-svg-icons";
import { faCheck } from "@fortawesome/sharp-solid-svg-icons/faCheck";
import { faCircleHalfStroke } from "@fortawesome/sharp-solid-svg-icons/faCircleHalfStroke";
import { faMinus } from "@fortawesome/sharp-solid-svg-icons/faMinus";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { useEffect, useState } from "react";

import data from "../capabilities.json";
import { Icon } from "./icon";

type Level = "full" | "partial" | "none" | "not_applicable";
type Cell = { level: Level; note?: string };
type Feature = { id: string; group: string; label: string; core: boolean };
type Engine = { id: string; name: string; rank: number; versions: string[] };

/** TABLE is docs/capabilities.json, which `just gen` writes from the engines' declarations. */
const TABLE = data as {
  features: Feature[];
  engines: Engine[];
  support: Record<string, Record<string, Cell>>;
};

/** COMPARED is how many databases the table shows at first, the most popular. */
const COMPARED = 6;

const MARKS: Record<Level, { icon: IconDefinition; label: string }> = {
  full: { icon: faCheck, label: "Full" },
  partial: { icon: faCircleHalfStroke, label: "Partial" },
  none: { icon: faXmark, label: "None" },
  not_applicable: { icon: faMinus, label: "Not applicable" },
};

const SORTS = {
  popularity: (a: Engine, b: Engine) => a.rank - b.rank,
  coverage: (a: Engine, b: Engine) => coverage(b) - coverage(a) || a.rank - b.rank,
  name: (a: Engine, b: Engine) => a.name.localeCompare(b.name),
};
type Sort = keyof typeof SORTS;

function cell(engine: Engine, feature: Feature): Cell {
  return TABLE.support[engine.id]?.[feature.id] ?? { level: "none" };
}

/** coverage is the share of the features that apply to an engine it has, a partial one counting half. */
function coverage(engine: Engine) {
  const levels = TABLE.features
    .map((feature) => cell(engine, feature).level)
    .filter((level) => level !== "not_applicable");
  const score = levels.reduce(
    (sum, level) => sum + (level === "full" ? 1 : level === "partial" ? 0.5 : 0),
    0,
  );
  return levels.length ? score / levels.length : 0;
}

function grouped(features: Feature[]) {
  const groups = new Map<string, Feature[]>();
  for (const feature of features)
    groups.set(feature.group, [...(groups.get(feature.group) ?? []), feature]);
  return [...groups];
}

/**
 * CapabilityTable is every feature by every database. `only` names engines by id, space separated: their columns
 * alone, with each note written out and no controls, for a database's own page.
 */
export function CapabilityTable({ only }: { only?: string }) {
  if (only) {
    const ids = only.split(" ");
    const engines = TABLE.engines.filter((engine) => ids.includes(engine.id));
    return (
      <Matrix
        columns={engines.map((engine) => ({ engine }))}
        features={TABLE.features}
        notes="inline"
      />
    );
  }
  return <Explorer />;
}

function Explorer() {
  const [sort, setSort] = useState<Sort>("popularity");
  const [compared, setCompared] = useState(() =>
    TABLE.engines
      .toSorted(SORTS.popularity)
      .slice(0, COMPARED)
      .map((engine) => engine.id),
  );
  const [search, setSearch] = useState("");
  const [differences, setDifferences] = useState(false);
  const [phone, setPhone] = useState(compared[0] ?? "");

  const engines = TABLE.engines.toSorted(SORTS[sort]);
  const shown = engines.filter((engine) => compared.includes(engine.id));
  const words = search.trim().toLowerCase();
  const features = TABLE.features.filter(
    (feature) =>
      (!words || `${feature.group} ${feature.label}`.toLowerCase().includes(words)) &&
      (!differences || new Set(shown.map((engine) => cell(engine, feature).level)).size > 1),
  );
  const toggle = (id: string) =>
    setCompared((ids) =>
      ids.includes(id)
        ? ids.length > 1
          ? ids.filter((other) => other !== id)
          : ids
        : [...ids, id],
    );

  return (
    <div className="cap">
      <div className="cap-controls">
        <fieldset className="cap-compared">
          <legend>Databases</legend>
          {engines.map((engine) => (
            <button
              key={engine.id}
              type="button"
              className="cap-chip"
              aria-pressed={compared.includes(engine.id)}
              onClick={() => toggle(engine.id)}
            >
              {engine.name}
            </button>
          ))}
        </fieldset>
        <label className="cap-field cap-phone">
          <span>Database</span>
          <select value={phone} onChange={(event) => setPhone(event.target.value)}>
            {engines.map((engine) => (
              <option key={engine.id} value={engine.id}>
                {engine.name}
              </option>
            ))}
          </select>
        </label>
        <label className="cap-field">
          <span>Find a feature</span>
          <input
            type="search"
            value={search}
            placeholder="SSH, import, plan…"
            onChange={(event) => setSearch(event.target.value)}
          />
        </label>
        <label className="cap-field">
          <span>Sort databases by</span>
          <select value={sort} onChange={(event) => setSort(event.target.value as Sort)}>
            <option value="popularity">Popularity</option>
            <option value="coverage">Coverage</option>
            <option value="name">Name</option>
          </select>
        </label>
        <label className="cap-check">
          <input
            type="checkbox"
            checked={differences}
            onChange={(event) => setDifferences(event.target.checked)}
          />
          Only where they differ
        </label>
      </div>
      <Legend />
      <Matrix
        columns={engines.map((engine) => ({
          engine,
          className:
            [
              compared.includes(engine.id) ? "" : "cap-off-wide",
              engine.id === phone ? "" : "cap-off-phone",
            ]
              .join(" ")
              .trim() || undefined,
        }))}
        features={features}
        notes="tooltip"
      />
    </div>
  );
}

function Legend() {
  return (
    <p className="cap-legend">
      {(Object.keys(MARKS) as Level[]).map((level) => (
        <span key={level} className={`cap-mark cap-${level}`}>
          <Icon icon={MARKS[level].icon} /> {MARKS[level].label}
        </span>
      ))}
      <span className="cap-legend-note">
        <span className="cap-mark cap-noted">
          <Icon icon={faCheck} />
        </span>
        Underlined: a note. Hover, focus, or tap the mark.
      </span>
    </p>
  );
}

/** Column is a database's column, and its class: cap-off-wide hides it on a wide screen, cap-off-phone on a phone. */
type Column = { engine: Engine; className?: string };

/** Notes is where a mark's note is read: in a tooltip over the mark, or written out under it. */
type Notes = "tooltip" | "inline";

function Matrix({
  columns,
  features,
  notes,
}: {
  columns: Column[];
  features: Feature[];
  notes: Notes;
}) {
  const [pinned, setPinned] = useState<string>();

  useEffect(() => {
    if (notes === "tooltip")
      void import("@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js");
  }, [notes]);

  useEffect(() => {
    if (!pinned) return;
    const unpin = (event: Event) => {
      if (
        event instanceof KeyboardEvent
          ? event.key === "Escape"
          : !(event.target as Element).closest?.(".cap-noted")
      )
        setPinned(undefined);
    };
    document.addEventListener("pointerdown", unpin);
    document.addEventListener("keydown", unpin);
    return () => {
      document.removeEventListener("pointerdown", unpin);
      document.removeEventListener("keydown", unpin);
    };
  }, [pinned]);

  return (
    <div
      className={notes === "tooltip" ? "cap-scroll" : "cap-scroll cap-inline"}
      // Marks with a note are the keyboard's way into the box that scrolls; a column that writes its notes out
      // has none, so the box itself is.
      tabIndex={notes === "tooltip" ? undefined : 0}
    >
      <table className="cap-table">
        <thead>
          <tr>
            <th scope="col" className="cap-feature">
              Feature
            </th>
            {columns.map(({ engine, className }) => (
              <th key={engine.id} scope="col" className={className}>
                <span className="cap-engine">{engine.name}</span>
                <span className="cap-version">{engine.versions.join(", ")}</span>
              </th>
            ))}
          </tr>
        </thead>
        {grouped(features).map(([group, rows]) => (
          <tbody key={group}>
            <tr className="cap-group">
              <th scope="colgroup" colSpan={columns.length + 1}>
                {group}
              </th>
            </tr>
            {rows.map((feature) => (
              <tr key={feature.id}>
                <th scope="row" className="cap-feature">
                  {feature.label}
                </th>
                {columns.map(({ engine, className }) => (
                  <td key={engine.id} className={className}>
                    <Mark
                      id={`cap-${engine.id}-${feature.id}`}
                      cell={cell(engine, feature)}
                      notes={notes}
                      pinned={pinned}
                      onPin={setPinned}
                    />
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        ))}
        {features.length === 0 && (
          <tbody>
            <tr>
              <td className="cap-empty" colSpan={columns.length + 1}>
                No feature matches.
              </td>
            </tr>
          </tbody>
        )}
      </table>
    </div>
  );
}

function Mark({
  id,
  cell,
  notes,
  pinned,
  onPin,
}: {
  id: string;
  cell: Cell;
  notes: Notes;
  pinned: string | undefined;
  onPin: (id: string | undefined) => void;
}) {
  const [near, setNear] = useState(false);
  const { icon, label } = MARKS[cell.level];
  const className = `cap-mark cap-${cell.level}`;
  if (!cell.note) {
    return (
      <span className={className}>
        <Icon icon={icon} label={label} />
      </span>
    );
  }
  if (notes === "inline") {
    return (
      <span className={className}>
        <Icon icon={icon} label={label} />
        <span className="cap-note">{cell.note}</span>
      </span>
    );
  }
  return (
    <>
      <button
        id={id}
        type="button"
        className={`${className} cap-noted`}
        aria-expanded={pinned === id}
        onMouseEnter={() => setNear(true)}
        onMouseLeave={() => setNear(false)}
        onFocus={() => setNear(true)}
        onBlur={() => setNear(false)}
        onClick={() => onPin(pinned === id ? undefined : id)}
      >
        <Icon icon={icon} label={label} />
      </button>
      <wa-tooltip for={id} trigger="manual" open={near || pinned === id}>
        {cell.note}
      </wa-tooltip>
    </>
  );
}
