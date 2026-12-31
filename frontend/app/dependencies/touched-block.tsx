import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import type { ChangeDependents, Dependency } from "~/gen/dbselect/v1/dependency_pb";
import { countOf, formatCount } from "~/lib/text";
import { DependencyRow } from "./dependency-row";
import {
  brokenRest,
  callName,
  changeHead,
  countedKinds,
  groupsOf,
  isLoud,
  objectKey,
  type Touch,
  touchedCount,
  touchedName,
} from "./model";
import { NotSeen, ShortList } from "./unseen";
import type { Remake, Touched } from "./use-dependents";

/** Shown is whether a block is open, and how often it was asked for: each time the focus goes to its head. */
export interface Shown {
  open: boolean;
  asked: number;
  show: () => void;
  toggle: () => void;
}

const shut = { open: false, asked: 0 };

/** useShown shuts the block once there is nothing to show, so what is changed next does not open it. */
export function useShown(any = true): Shown {
  const [state, setState] = useState(shut);
  if (!any && state !== shut) {
    setState(shut);
  }
  const show = () => setState(({ asked }) => ({ open: true, asked: asked + 1 }));
  return {
    ...state,
    show,
    toggle: () => (state.open ? setState({ ...state, open: false }) : show()),
  };
}

/** TouchedChip counts what uses what changes drop or retype, and opens the block that lists it. */
export function TouchedChip({
  touches,
  shown,
  of,
}: {
  touches: readonly Touch[];
  shown: Shown;
  /** of names what is used, where what the chip stands beside does not. */
  of?: string;
}) {
  const count = touchedCount(touches);
  const loud = isLoud(touches);
  const text = `used by ${formatCount(count)}`;
  return count === 0 ? null : (
    <button
      type="button"
      className={`chip chip-menu${loud ? " chip-danger" : ""}`}
      aria-label={of && `${text}: ${of}`}
      aria-expanded={shown.open}
      onClick={shown.toggle}
    >
      {loud && <FontAwesomeIcon icon={faTriangleExclamation} />}
      {text}
    </button>
  );
}

/**
 * TouchedBlock is what uses what changes drop or retype, by what becomes of it: what stops a change, what goes with
 * it, what it leaves broken. More than one change is each under a head of its own.
 */
export function TouchedBlock({
  touched,
  subject,
  heading,
  asked = 0,
  remake,
}: {
  touched: Touched;
  /** subject is what is being dropped or changed, as the wait and a failure name it: "these", "orders". */
  subject: string;
  /** heading is the block's own, which takes the focus each time asked rises. */
  heading?: string;
  asked?: number;
  /** remake is the consent to drop and remake the views in the way, where the engine can. */
  remake?: Remake;
}) {
  const head = useRef<HTMLHeadingElement>(null);
  const id = useId();
  useEffect(() => {
    if (asked > 0) {
      head.current?.focus();
    }
  }, [asked]);
  const { all } = touched;
  const levels = all.flatMap((t) => (t.change.level ? [t.change.level] : []));
  const records = [...new Set(levels.map((l) => l.records))].filter(Boolean);
  // The views in the way are one consent for every change, asked under the last of them.
  const last = all.findLast((t) => t.change.views.length > 0);
  return (
    <section
      className="touched"
      aria-label={heading === undefined ? `What uses ${subject}` : undefined}
      aria-labelledby={heading === undefined ? undefined : id}
    >
      {heading !== undefined && (
        <h3 ref={head} id={id} className="touched-head" tabIndex={-1}>
          {heading}
        </h3>
      )}
      {touched.reading && <Busy>Reading what uses {subject}…</Busy>}
      {touched.error ? (
        <ErrorCallout
          title={`What uses ${subject} could not be read`}
          error={touched.error}
          onRetry={touched.again}
          retrying={touched.retrying}
        />
      ) : (
        levels.length > 0 && (
          <>
            <ShortList unread={levels.flatMap((l) => l.unread)} />
            {records.map((sentence) => (
              <p key={sentence} className="stage-note">
                {sentence}
              </p>
            ))}
            {all.map((t) => (
              <TouchedChange
                key={`${t.key} ${t.change.part}`}
                change={t.change}
                headed={all.length > 1}
              >
                {t === last && remake && <ViewsInTheWay remake={remake} />}
              </TouchedChange>
            ))}
            <NotSeen engine={levels.map((l) => l.notSeen)} />
          </>
        )
      )}
    </section>
  );
}

function TouchedChange({
  change,
  headed,
  children,
}: {
  change: ChangeDependents;
  headed: boolean;
  children?: ReactNode;
}) {
  const groups = groupsOf(change);
  return (
    <div className="touched-change">
      {headed && <h4 className="touched-change-head mono">{changeHead(change)}</h4>}
      {groups.length === 0 && (
        <p className="touched-none">
          Nothing found that uses <span className="mono">{touchedName(change)}</span>.
        </p>
      )}
      {groups.map((group) => (
        <div key={group.title} className="touched-group">
          <p className="eyebrow">
            {group.title}{" "}
            <span className={group.danger ? "chip chip-danger" : "chip"}>
              {formatCount(group.count)}
            </span>
          </p>
          <p className="stage-note">{group.sentence}</p>
          <ul className="touched-list" aria-label={group.title}>
            {group.items.map((d) => (
              <li key={d.object ? objectKey(d.object) : ""}>
                <DependencyRow dependency={d} home={change.object} />
              </li>
            ))}
            {group.own.length > 0 && <Own parts={group.own} />}
          </ul>
        </div>
      ))}
      {children}
    </div>
  );
}

/** Own is a table's or a column's own keys, indexes, and checks in one line. */
function Own({ parts }: { parts: readonly Dependency[] }) {
  const objects = parts.flatMap((d) => (d.object ? [d.object] : []));
  return (
    <li>
      <span className="text-quiet">Its own {countedKinds(objects).join(", ")}:</span>{" "}
      <span className="touched-own mono">{objects.map((o) => o.name).join(", ")}</span>
    </li>
  );
}

/** ViewsInTheWay lists the views a type change is refused for, and asks to drop and make them again around it. */
function ViewsInTheWay({ remake }: { remake: Remake }) {
  const { views, offered, on, set } = remake;
  const byHand = views.filter((v) => v.byHand !== "");
  const able = views.filter((v) => v.byHand === "");
  const named = (v: { schema: string; name: string }) => `${v.schema}.${v.name}`;
  return (
    <div className="touched-views">
      {able.length > 0 && (
        <p>
          <span className="text-quiet">
            {countOf(able.length, "view")} in the way, in the order they are dropped:
          </span>{" "}
          <span className="mono">{able.map(named).join(", ")}</span>
        </p>
      )}
      {byHand.length > 0 && (
        <>
          <ul className="touched-list" aria-label="Views to drop by hand">
            {byHand.map((v) => (
              <li key={named(v)}>
                <span className="mono">{named(v)}</span>
                <span className="text-quiet"> {v.byHand}</span>
              </li>
            ))}
          </ul>
          <p className="stage-note">
            This change can be made once {byHand.length === 1 ? "that view is" : "those views are"}{" "}
            dropped by hand.
          </p>
        </>
      )}
      {offered && (
        <wa-switch
          size="s"
          checked={on}
          onInput={(e) => set((e.target as WaSwitch).checked)}
          hint="Each is dropped, the column changed, and the view made again with its owner, grants, and comments, in one transaction. Only views the database records are touched."
        >
          Drop and remake {views.length === 1 ? "this view" : `these ${views.length} views`}
        </wa-switch>
      )}
    </div>
  );
}

/** NAMES is how many of what is left broken a sentence names. */
const NAMES = 5;

/** LeftBroken names what stays and fails once changes are applied. */
export function LeftBroken({ broken }: { broken: readonly Dependency[] }) {
  const names = broken.slice(0, NAMES).flatMap((d) => (d.object ? [callName(d.object)] : []));
  const more = broken.length - names.length;
  const said = [
    ...names.map((name) => (
      <span key={name} className="mono">
        {name}
      </span>
    )),
    ...(more > 0 ? [`${formatCount(more)} more`] : []),
  ];
  return broken.length === 0 ? null : (
    <p className="danger-lead">
      <FontAwesomeIcon icon={faTriangleExclamation} />
      <span>
        {said.map((part, i) => [
          i === 0 ? "" : i < said.length - 1 ? ", " : said.length === 2 ? " and " : ", and ",
          part,
        ])}{" "}
        {brokenRest(broken)}
      </span>
    </p>
  );
}
