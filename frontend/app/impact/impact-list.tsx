import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faCircleQuestion } from "@fortawesome/sharp-solid-svg-icons/faCircleQuestion";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { SqlText } from "~/table/sql-text";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";
import { alarms, blocks, type Judged, lineOf, shortSize, sizeOf } from "./impact";
import type { Impact } from "./use-impact";

/** ImpactLine says what one statement blocks, and for how large a table. A harmless one has no line. */
function ImpactLine({ item, where }: { item: Judged; where: string }) {
  const { table, change, level } = item;
  if (level === "none") {
    return null;
  }
  const { loud, rest } = lineOf(item);
  const counted = table.estimateTime && timestampDate(table.estimateTime);
  return (
    <div className="impact-line" data-level={level}>
      {level !== "quiet" && (
        <FontAwesomeIcon icon={level === "alarm" ? faTriangleExclamation : faCircleQuestion} />
      )}
      <div>
        <p>
          {loud && <strong>{loud}</strong>}
          {rest}
          {level === "unknown" ? (
            <> {change.reason}</>
          ) : (
            <>
              {" · "}
              <span className="impact-size">
                {sizeOf(table)}
                {counted && ` when counted on ${counted.toLocaleDateString()}`}
                {where}
              </span>
            </>
          )}
        </p>
        {level !== "unknown" && (
          <p className="text-quiet">
            {change.lock && (
              <>
                Lock: <span className="mono">{change.lock}</span>.{" "}
              </>
            )}
            {change.reason}
          </p>
        )}
      </div>
    </div>
  );
}

/** Gentler is another way to a change, in words, with its statements to copy or to open in a query tab. */
function Gentler({ item, position, after }: { item: Judged; position: number; after: string }) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const way = item.change.gentler;
  if (way === undefined || item.level === "none") {
    return null;
  }
  const sql = way.statements.join("\n");
  return (
    <div className="impact-gentler">
      <p>
        <span className="eyebrow">Gentler</span> {way.advice}
      </p>
      {sql !== "" && (
        <>
          <SqlText text={sql} label={`The gentler way for statement ${position}`} />
          <div className="impact-open">
            <wa-button
              size="s"
              appearance="outlined"
              onClick={() => void navigate(tabHref(connection.id, store.newQueryTab(`${sql}\n`)))}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faTerminal} />
              </span>
              Open as SQL
              <span className="wa-visually-hidden">the gentler way for statement {position}</span>
            </wa-button>
            <span className="text-quiet">Run it there, then {after}.</span>
          </div>
        </>
      )}
    </div>
  );
}

/** speaks is whether any change has something to say, so the statements are drawn with their lines. */
export function speaks(impact: Impact): boolean {
  return impact.all.some((j) => j.level !== "none");
}

/**
 * ImpactList is the statements that change tables, each with what it blocks under it and the gentler way there is.
 * What is harmless by a rule is its SQL alone, or left out where the statements are drawn elsewhere.
 */
export function ImpactList({
  impact,
  label,
  loudOnly = false,
  where = "",
  after,
}: {
  impact: Impact;
  label: string;
  /** loudOnly leaves out what has nothing to say. */
  loudOnly?: boolean;
  /** where follows a table's size, naming a compare's target. */
  where?: string;
  /** after is what to do once the gentler way has run. */
  after: string;
}) {
  const items = impact.all.map((item, i) => ({ item, position: i + 1 }));
  return (
    <>
      <ol className="impact-list" aria-label={label}>
        {items
          .filter(({ item }) => !loudOnly || item.level !== "none")
          .map(({ item, position }) => (
            <li key={position}>
              {item.change.statements.length > 0 ? (
                <SqlText text={item.change.statements.join("\n")} label={`Statement ${position}`} />
              ) : (
                item.level !== "none" && <span className="mono">{item.change.change}</span>
              )}
              <ImpactLine item={item} where={where} />
              <Gentler item={item} position={position} after={after} />
            </li>
          ))}
      </ol>
      <p className="impact-foot text-quiet">
        From rules measured on this kind of database, read with each table's size.{" "}
        {impact.oneTransaction &&
          "Apply runs in one transaction, which keeps every lock to its end. "}
        Any change waits for the transactions open on its table, and what comes after waits behind
        it.
      </p>
    </>
  );
}

/** ImpactUnread is why what the changes lock is not known. */
export function ImpactUnread({ impact }: { impact: Impact }) {
  return impact.error ? (
    <ErrorCallout
      title="What these changes lock could not be read"
      error={impact.error}
      onRetry={impact.again}
    />
  ) : null;
}

/** ImpactChips are the worst of what the changes block, and that some are not known, each opening the statements. */
export function ImpactChips({
  impact,
  open,
  onToggle,
  counted = false,
}: {
  impact: Impact;
  open: boolean;
  onToggle: () => void;
  /** counted says how many changes block and how many are not known, for changes to many tables. */
  counted?: boolean;
}) {
  const loud = alarms(impact.all);
  const unknown = impact.all.filter((j) => j.level === "unknown").length;
  const largest = loud.toSorted((a, b) =>
    Number(b.table.sizeBytes + b.table.fileSizeBytes - a.table.sizeBytes - a.table.fileSizeBytes),
  )[0];
  const size = largest && shortSize(largest.table);
  return (
    <>
      {loud.length > 0 && (
        <button
          type="button"
          className="chip chip-danger chip-menu"
          aria-expanded={open}
          onClick={onToggle}
        >
          <FontAwesomeIcon icon={faTriangleExclamation} />
          {counted
            ? `${loud.length} ${loud.length === 1 ? "blocks" : "block"} a table`
            : `blocks ${blocks(loud)}`}
          {!counted && size && <span className="chip-name">· {size}</span>}
        </button>
      )}
      {(unknown > 0 || impact.error) && (
        <button type="button" className="chip chip-menu" aria-expanded={open} onClick={onToggle}>
          <FontAwesomeIcon icon={faCircleQuestion} />
          {counted && unknown > 0 ? `${unknown} not known` : "locks not known"}
        </button>
      )}
    </>
  );
}
