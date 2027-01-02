import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faBug } from "@fortawesome/sharp-solid-svg-icons/faBug";
import { faLockKeyhole } from "@fortawesome/sharp-solid-svg-icons/faLockKeyhole";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { UseQueryResult } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import {
  type CheckDebugResponse,
  DebugComparison,
  type DebugProblem,
  type DebugUnit,
} from "~/gen/dbselect/v1/debug_pb";
import { typed } from "~/lib/events";
import { identity } from "~/lib/session";
import { countOf, listOf } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { useWorkspace } from "~/workspace/context";
import { breakpoints, useBreakpoints } from "./breakpoints";
import {
  comparisons,
  conditionSays,
  frameName,
  leavesSays,
  limitChoices,
  lineOf,
  minutesText,
  PASS_MAX,
  passOf,
  passSays,
  type Point,
  pointSays,
  sentence,
  type Session,
  takesNoValue,
  unitKey,
  waitersSay,
  whenSays,
} from "./model";
import { setDebugOptions, useDebugOptions } from "./options";
import { debugs, holdersWaiting, type Live } from "./store";
import { Variables, Watches } from "./variables";

/** Section is one part of the debugger's panel under its small heading. */
function Section({
  title,
  of,
  count,
  id,
  children,
}: {
  title: string;
  /** of names what the section is of, in its own letters. */
  of?: string;
  count?: number;
  id?: string;
  children: ReactNode;
}) {
  return (
    <section className="debug-section" id={id} aria-label={title}>
      <h2 className="eyebrow debug-section-head">
        {title}
        {of !== undefined && <span className="mono debug-section-of">{of}</span>}
        {count !== undefined && count > 0 && <span className="debug-count">{count}</span>}
      </h2>
      {children}
    </section>
  );
}

/**
 * DebugRun is the debugger's panel while a routine is debugged: the variables of the frame that is picked, and beside
 * them the stack, the breakpoints, and what the run holds. A narrow pane stacks them.
 */
export function DebugRun({ live, onOpenUnit }: { live: Live; onOpenUnit?: (p: Point) => void }) {
  const frame = live.frames.find((f) => f.index === live.frame);
  return (
    <div className="debug-run">
      <div className="debug-main">
        <Section title="Variables" of={frame && frameName(frame)}>
          <Variables live={live} />
          <Watches live={live} />
        </Section>
      </div>
      <div className="debug-side">
        <Section title="Call stack" count={live.frames.length}>
          <Stack live={live} />
        </Section>
        <Section title="What it holds" id="debug-holds">
          <Holds live={live} />
        </Section>
        <Section title="Breakpoints" count={useBreakpoints(live.identity).length}>
          <Points
            identity={live.identity}
            hit={live.phase === "paused" ? live.hit : []}
            unjudged={live.phase === "paused" ? live.unjudged : []}
            passes={live.passes}
            onOpen={onOpenUnit}
          />
          <StopOnExceptions
            check={live.check}
            checked={live.stopOnExceptions}
            onChange={(on) => debugs.setStopOnExceptions(live.place, on)}
          />
        </Section>
      </div>
    </div>
  );
}

/** Stack is the call stack of the last stop, the innermost first: a frame picked shows its source and its variables. */
function Stack({ live }: { live: Live }) {
  if (live.frames.length === 0) {
    return <p className="stage-note">It has not stopped yet.</p>;
  }
  return (
    <ol className="debug-stack">
      {live.frames.map((f) => (
        <li key={f.index}>
          <button
            type="button"
            className="debug-frame"
            aria-current={f.index === live.frame ? "true" : undefined}
            onClick={() => debugs.selectFrame(live.place, f.index)}
          >
            <span className="mono debug-frame-name">{frameName(f)}</span>
            <span className="debug-frame-line">
              {lineOf(f) || "no line"}
              {f.index !== 0 && <span className="wa-visually-hidden">, called from here</span>}
            </span>
          </button>
        </li>
      ))}
    </ol>
  );
}

/** Holds is what the run's session holds in the database, and how many sessions wait for it. */
function Holds({ live }: { live: Live }) {
  const { holds } = live;
  const waiting = holdersWaiting(holds);
  if (live.holdsError !== undefined && !holds) {
    return (
      <ErrorCallout
        title="What it holds could not be read"
        error={live.holdsError}
        onRetry={() => void debugs.readHolds(live.place)}
      />
    );
  }
  if (!holds) {
    return (
      <p className="stage-note">
        {live.phase === "starting" ? "Nothing yet." : <Busy timed={false}>Reading…</Busy>}
      </p>
    );
  }
  if (holds.unreadable !== "") {
    return (
      <div className="debug-fix">
        <p className="stage-note">{sentence(holds.unreadable)}</p>
        {holds.statement !== "" && <Statement text={holds.statement} />}
      </div>
    );
  }
  if (holds.locks.length === 0) {
    return (
      <p className="stage-note">
        {holds.transaction
          ? "A transaction, and no lock that another session could wait for."
          : "Nothing: it has changed and locked nothing yet."}
      </p>
    );
  }
  return (
    <>
      <p className={waiting > 0 ? "debug-holds-waits" : "stage-note"}>
        {waiting > 0
          ? `${waitersSay(waiting)} for it, until ${live.name} ends.`
          : "No other session waits for it."}
      </p>
      <ul className="debug-locks">
        {holds.locks.map((lock, i) => (
          <li key={i} className="debug-lock" data-waits={lock.waiting > 0 ? "true" : undefined}>
            <FontAwesomeIcon icon={faLockKeyhole} className="text-quiet" />
            <span className="debug-lock-what">
              <span className="mono">
                {lock.name === ""
                  ? ""
                  : lock.schema === ""
                    ? lock.name
                    : `${lock.schema}.${lock.name}`}
              </span>{" "}
              {lock.what}
              {lock.mode !== "" && <span className="debug-lock-mode mono"> {lock.mode}</span>}
            </span>
            {lock.waiting > 0 && (
              <span className="chip chip-warning">{countOf(lock.waiting, "waiter")}</span>
            )}
          </li>
        ))}
      </ul>
    </>
  );
}

/** Statement is SQL that puts something right, for whoever may run it: shown, and copied or opened. */
function Statement({ text, onOpen }: { text: string; onOpen?: (sql: string) => void }) {
  return (
    <div className="debug-statement">
      <SqlText text={text} label="What puts it right" />
      <span className="debug-statement-actions">
        <wa-copy-button value={text} copy-label="Copy the statement"></wa-copy-button>
        {onOpen && (
          <wa-button size="s" appearance="plain" onClick={() => onOpen(text)}>
            Open in a query tab
          </wa-button>
        )}
      </span>
    </div>
  );
}

/** optionOf is the value of the option a select's input event chose. */
function optionOf(event: Event): string {
  return String((event.target as WaSelect).value);
}

/**
 * When is where a breakpoint is told what to wait for before it stops the run: a condition of one variable, a
 * comparison, and one value, the first pass to stop at, or both.
 */
function When({ identity, point, onDone }: { identity: string; point: Point; onDone: () => void }) {
  const [path, setPath] = useState(point.condition?.path ?? "");
  const [comparison, setComparison] = useState(
    point.condition?.comparison ?? DebugComparison.EQUAL,
  );
  const [value, setValue] = useState(point.condition?.value ?? "");
  const [pass, setPass] = useState(point.pass === undefined ? "" : String(point.pass));
  // What is wrong is said under the field it is about: a narrow pane shows only a part of the form.
  const [wrong, setWrong] = useState<{ of: "condition" | "pass"; says: string }>();
  const bare = takesNoValue(comparison);
  const set = () => {
    const named = path.trim();
    const from = passOf(pass);
    if (Number.isNaN(from)) {
      setWrong({ of: "pass", says: "A pass is a whole number, from 1 on." });
      return;
    }
    if (named === "" && (from === undefined || value !== "")) {
      setWrong({
        of: "condition",
        says:
          from === undefined
            ? "Name the variable to compare, or give the pass to stop at."
            : "Name the variable to compare.",
      });
      return;
    }
    breakpoints.setWhen(
      identity,
      point.id,
      named === "" ? undefined : { path: named, comparison, value: bare ? "" : value },
      from,
    );
    onDone();
  };
  const focus = (input: WaInput | null) => {
    void input?.updateComplete.then(() => {
      if (input.isConnected && document.activeElement?.closest(".debug-when") === null) {
        input.focus();
      }
    });
  };
  return (
    <form
      className="debug-when"
      aria-label={`When line ${point.line} of ${point.unit.name} stops the run`}
      onSubmit={(e) => {
        e.preventDefault();
        set();
      }}
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.stopPropagation();
          onDone();
        } else if (e.key === "Enter" && (e.target as Element).localName === "wa-input") {
          e.preventDefault();
          set();
        }
      }}
    >
      <div className="debug-when-fields">
        <wa-input
          ref={focus}
          size="s"
          className="mono-value debug-when-path"
          label="Variable"
          placeholder="Its name, or its path"
          autocapitalize="off"
          spellcheck={false}
          value={path}
          onInput={(e) => {
            setPath(typed(e));
            setWrong(undefined);
          }}
        ></wa-input>
        <wa-select
          size="s"
          className="debug-when-sign"
          label="Comparison"
          value={String(comparison)}
          onInput={(e) => setComparison(Number(optionOf(e)) as DebugComparison)}
        >
          {comparisons.map((c) => (
            <wa-option key={c.comparison} value={String(c.comparison)}>
              {c.sign}
            </wa-option>
          ))}
        </wa-select>
        {!bare && (
          <wa-input
            size="s"
            className="mono-value debug-when-value"
            label="Value"
            placeholder="One value, without quotes"
            autocapitalize="off"
            spellcheck={false}
            value={value}
            onInput={(e) => {
              setValue(typed(e));
              setWrong(undefined);
            }}
          ></wa-input>
        )}
      </div>
      {wrong?.of === "condition" && (
        <p className="field-error" role="alert">
          {wrong.says}
        </p>
      )}
      <p className="field-hint">
        The run stops on line {point.line} only when this holds. A comparison with NULL never holds:
        test for it with is null.
      </p>
      <wa-input
        size="s"
        type="number"
        inputmode="numeric"
        min={1}
        max={PASS_MAX}
        className="mono-value debug-when-pass"
        label="Stop at pass"
        placeholder="1"
        autocomplete="off"
        value={pass}
        onInput={(e) => {
          setPass(typed(e));
          setWrong(undefined);
        }}
      ></wa-input>
      {wrong?.of === "pass" && (
        <p className="field-error" role="alert">
          {wrong.says}
        </p>
      )}
      <p className="field-hint">
        The run goes by line {point.line} until it has come to it this many times, and stops there
        from then on. With a condition, only the times it holds count.
      </p>
      <div className="form-actions">
        <wa-button size="s" type="submit" appearance="outlined">
          Set
        </wa-button>
        {whenSays(point) !== "" && (
          <wa-button
            size="s"
            appearance="plain"
            onClick={() => {
              breakpoints.setWhen(identity, point.id, undefined);
              onDone();
            }}
          >
            Stop every time
          </wa-button>
        )}
        <wa-button size="s" appearance="plain" onClick={onDone}>
          Cancel
        </wa-button>
      </div>
    </form>
  );
}

/**
 * Points are the breakpoints kept for the database, every routine's: each turned off and on, told what to wait for,
 * or removed.
 */
function Points({
  identity,
  hit = [],
  unjudged = [],
  passes,
  onOpen,
}: {
  identity: string;
  /** hit are the ones the run stands at. */
  hit?: string[];
  /** unjudged are the ones it stands at because their condition could not be judged. */
  unjudged?: Session["unjudged"];
  /** passes are each one's while a run is on, which are shown beside it. */
  passes?: Session["passes"];
  /** onOpen shows a breakpoint's line in its source. */
  onOpen?: (p: Point) => void;
}) {
  const points = useBreakpoints(identity);
  const [writing, setWriting] = useState<string>();
  if (points.length === 0) {
    return (
      <p className="stage-note">
        None. Click beside a line of the source, or press F9 on it, and the routine stops there.
      </p>
    );
  }
  return (
    <ul className="debug-points">
      {points.map((p) => {
        const says = pointSays(p);
        const why = unjudged.find((u) => u.id === p.id)?.why;
        const here = hit.includes(p.id) || why !== undefined;
        const waits = whenSays(p);
        const counted = passes && !p.disabled ? passSays(passes[p.id] ?? 0, p.pass) : "";
        return (
          <li
            key={p.id}
            className="debug-point"
            data-hit={here ? "true" : undefined}
            data-state={p.said?.state}
          >
            <wa-checkbox
              size="s"
              checked={!p.disabled}
              onInput={(e) =>
                breakpoints.setDisabled(identity, p.id, !(e.target as WaCheckbox).checked)
              }
            >
              <span className="wa-visually-hidden">
                Stop at line {p.line} of {p.unit.name}
              </span>
            </wa-checkbox>
            <span className="debug-point-where">
              {onOpen ? (
                <button type="button" className="debug-point-open" onClick={() => onOpen(p)}>
                  <span className="mono truncate">{p.unit.name}</span>
                  <span className="debug-point-line">line {p.line}</span>
                </button>
              ) : (
                <>
                  <span className="mono truncate">{p.unit.name}</span>
                  <span className="debug-point-line">line {p.line}</span>
                </>
              )}
              {here && <span className="chip chip-highlight">here</span>}
              {counted !== "" && (
                <span className="chip chip-quiet debug-point-pass">{counted}</span>
              )}
              {says !== "" && <span className="debug-point-says">{says}</span>}
              {why !== undefined && (
                <span className="debug-point-says">
                  Its condition could not be judged, so it stopped. {sentence(why)}
                </span>
              )}
              {writing !== p.id && (
                <button type="button" className="debug-point-when" onClick={() => setWriting(p.id)}>
                  {waits === "" ? (
                    "Stop only when…"
                  ) : p.condition ? (
                    <>
                      only when <span className="mono">{conditionSays(p.condition)}</span>
                      {waits.slice(whenSays({ condition: p.condition }).length)}
                    </>
                  ) : (
                    waits
                  )}
                  <span className="wa-visually-hidden">
                    {" "}
                    (the condition of line {p.line} of {p.unit.name})
                  </span>
                </button>
              )}
            </span>
            <button
              type="button"
              className="debug-var-set"
              aria-label={`Remove the breakpoint on line ${p.line} of ${p.unit.name}`}
              title="Remove it"
              onClick={() => breakpoints.remove(identity, p.id)}
            >
              <FontAwesomeIcon icon={faXmark} />
            </button>
            {writing === p.id && (
              <When identity={identity} point={p} onDone={() => setWriting(undefined)} />
            )}
          </li>
        );
      })}
    </ul>
  );
}

/** StopOnExceptions turns stopping at each exception on and off, or says why the engine cannot. */
function StopOnExceptions({
  check,
  checked,
  onChange,
}: {
  check: CheckDebugResponse | undefined;
  checked: boolean;
  onChange: (on: boolean) => void;
}) {
  const unsupported = check?.support?.stopOnExceptionsUnsupported ?? "";
  return (
    <div className="debug-option">
      <wa-checkbox
        size="s"
        checked={checked && unsupported === ""}
        disabled={unsupported !== ""}
        onInput={(e) => onChange((e.target as WaCheckbox).checked)}
      >
        Stop at each exception as it is raised
      </wa-checkbox>
      {unsupported !== "" && <p className="field-hint">{sentence(unsupported)}</p>}
    </div>
  );
}

/** namesOf names units in a sentence. */
function namesOf(units: DebugUnit[]): string {
  return listOf(units.map((u) => u.name));
}

/**
 * Preflight is the debugger's panel before a run: what stands in its way and what puts each right, how it is
 * started, and what it would hold while it stands paused, all before anything is asked of the database.
 */
export function Preflight({
  check,
  name,
  why,
  limit,
  busy,
  onLimit,
  onStart,
  onPrepare,
  onPutBack,
  onOpenSql,
  onOpenUnit,
}: {
  check: UseQueryResult<CheckDebugResponse>;
  /** name is the routine as its tab names it. */
  name: string;
  /** why says what keeps Debug off before the database is asked anything. */
  why: string;
  /** limit is the pause limit picked, in milliseconds, or undefined for the connection's own. */
  limit: number | undefined;
  busy: boolean;
  onLimit: (ms: number) => void;
  onStart: () => void;
  onPrepare: (problems: DebugProblem[]) => void;
  onPutBack: (units: DebugUnit[]) => void;
  onOpenSql: (sql: string) => void;
  onOpenUnit?: (p: Point) => void;
}) {
  const { connection } = useWorkspace();
  const options = useDebugOptions();
  const kept = identity(connection);
  const points = useBreakpoints(kept);
  const data = check.data;
  const blocking = data?.problems.filter((p) => p.blocks) ?? [];
  // A routine that is not compiled for debugging still runs, but stops nowhere: that comes before the start too.
  const uncompiled = data?.problems.filter((p) => !p.blocks && p.prepare) ?? [];
  const others = data?.problems.filter((p) => !p.blocks && !p.prepare) ?? [];
  const preparable = data?.problems.filter((p) => p.prepare) ?? [];
  // Each can be left out: compiling a package's specification touches what uses the package.
  const [left, setLeft] = useState<string[]>([]);
  const leftOut = (p: DebugProblem) => p.unit !== undefined && left.includes(unitKey(p.unit));
  const taken = preparable.filter((p) => !leftOut(p));
  const pick = (p: DebugProblem) =>
    preparable.length > 1 && p.unit
      ? {
          checked: !leftOut(p),
          onChange: (on: boolean) => {
            const key = unitKey(p.unit!);
            setLeft((now) => (on ? now.filter((k) => k !== key) : [...now, key]));
          },
        }
      : undefined;
  const compile = preparable.length > 0 && (
    <div className="form-actions">
      <wa-button
        size="s"
        variant="brand"
        appearance="outlined"
        disabled={connection.readOnly || taken.length === 0}
        onClick={() => onPrepare(taken)}
      >
        Compile for debugging…
      </wa-button>
      <span className="field-hint">
        {connection.readOnly
          ? "This session is read-only, so it compiles nothing."
          : taken.length === 0
            ? "None is picked to compile."
            : "You see each statement and what it does before it runs."}
      </span>
    </div>
  );
  const nowhere = !points.some((p) => !p.disabled);
  const own = data?.pauseLimit ? Number(data.pauseLimit.seconds) * 1000 : 0;
  const longest = data?.maxPauseLimit ? Number(data.maxPauseLimit.seconds) * 1000 : own;
  const picked = limit ?? own;

  return (
    <div className="debug-preflight">
      <div className="debug-main">
        {check.isPending ? (
          <Busy>Asking what {name} needs to be debugged…</Busy>
        ) : check.error ? (
          <ErrorCallout
            title="What the debugger needs could not be read"
            error={check.error}
            onRetry={() => void check.refetch()}
            retrying={check.isFetching}
          />
        ) : null}
        {blocking.length > 0 && (
          <Section title="Before it starts" count={blocking.length}>
            <ul className="debug-problems">
              {blocking.map((p, i) => (
                <Problem
                  key={i}
                  problem={p}
                  pick={p.prepare ? pick(p) : undefined}
                  onOpenSql={onOpenSql}
                />
              ))}
            </ul>
            {uncompiled.length === 0 && compile}
          </Section>
        )}
        {uncompiled.length > 0 && (
          <Section title="Not compiled for debugging" count={uncompiled.length}>
            <ul className="debug-problems">
              {uncompiled.map((p, i) => (
                <Problem
                  key={i}
                  problem={p}
                  pick={p.prepare ? pick(p) : undefined}
                  onOpenSql={onOpenSql}
                />
              ))}
            </ul>
            {compile}
          </Section>
        )}
        <Section title="Start">
          <div className="form-actions">
            <wa-button
              size="s"
              appearance="outlined"
              disabled={why !== "" || blocking.length > 0 || check.isPending}
              loading={busy}
              onClick={onStart}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faBug} />
              </span>
              Debug
            </wa-button>
            <span className="field-hint">
              {why ||
                (blocking.length > 0
                  ? `${countOf(blocking.length, "thing")} above ${blocking.length === 1 ? "stands" : "stand"} in the way.`
                  : "F5. It calls the routine with the arguments as they are filled in.")}
            </span>
          </div>
          <div className="debug-option">
            <wa-checkbox
              size="s"
              checked={options.stopAtStart || nowhere}
              disabled={nowhere}
              onInput={(e) => setDebugOptions({ stopAtStart: (e.target as WaCheckbox).checked })}
            >
              Stop at its first line
            </wa-checkbox>
            {nowhere && (
              <p className="field-hint">No breakpoint is on, so it stops at its first line.</p>
            )}
          </div>
          <StopOnExceptions
            check={data}
            checked={options.stopOnExceptions}
            onChange={(on) => setDebugOptions({ stopOnExceptions: on })}
          />
          {data && own > 0 && (
            <div className="debug-option">
              <wa-select
                size="s"
                className="debug-limit"
                label="End it when it has stood paused for"
                value={String(picked)}
                onInput={(e) => onLimit(Number(optionOf(e)))}
              >
                {limitChoices(own, longest).map((ms) => (
                  <wa-option key={ms} value={String(ms)}>
                    {minutesText(ms)}
                  </wa-option>
                ))}
              </wa-select>
              <p className="field-hint">
                A paused routine keeps its locks, so one that stands paused this long is stopped
                {data.commitsItself ? "" : " and rolled back"}. While it is paused, More time starts
                the count again.
                {connection.confirmWrites &&
                  " This connection confirms writes, so it starts short."}
              </p>
            </div>
          )}
        </Section>
        {others.length > 0 && (
          <Section title="Worth knowing" count={others.length}>
            <ul className="debug-problems">
              {others.map((p, i) => (
                <Problem
                  key={i}
                  problem={p}
                  pick={p.prepare ? pick(p) : undefined}
                  onOpenSql={onOpenSql}
                />
              ))}
            </ul>
          </Section>
        )}
      </div>
      <div className="debug-side">
        {data && (
          <Section title="While it is paused">
            <Effects check={data} />
          </Section>
        )}
        <Section title="Breakpoints" count={points.length}>
          <Points identity={kept} onOpen={onOpenUnit} />
        </Section>
        {data && data.prepared.length > 0 && (
          <Section title="Compiled for debugging" count={data.prepared.length}>
            <p className="stage-note">
              {namesOf(data.prepared)} {data.prepared.length === 1 ? "is" : "are"} compiled for
              debugging, which runs slower. Put back,{" "}
              {data.prepared.length === 1 ? "it is" : "they are"} compiled as before.
            </p>
            <div className="form-actions">
              <wa-button
                size="s"
                appearance="outlined"
                disabled={connection.readOnly}
                onClick={() => onPutBack(data.prepared)}
              >
                Put back…
              </wa-button>
            </div>
          </Section>
        )}
      </div>
    </div>
  );
}

/** Problem is one thing in a run's way, with what puts it right: in words, and as the statement where there is one. */
function Problem({
  problem,
  pick,
  onOpenSql,
}: {
  problem: DebugProblem;
  /** pick is whether Compile for debugging takes this one, where the customer may leave it out. */
  pick?: { checked: boolean; onChange: (on: boolean) => void };
  onOpenSql: (sql: string) => void;
}) {
  return (
    <li className="debug-problem" data-blocks={problem.blocks ? "true" : undefined}>
      <FontAwesomeIcon
        icon={faTriangleExclamation}
        className={problem.blocks ? "debug-problem-mark" : "text-quiet"}
      />
      <div className="debug-fix">
        <p className="debug-problem-says">{sentence(problem.message)}</p>
        {problem.fix !== "" && <p className="stage-note">{sentence(problem.fix)}</p>}
        {problem.statement !== "" && <Statement text={problem.statement} onOpen={onOpenSql} />}
        {pick && (
          <wa-checkbox
            size="s"
            checked={pick.checked}
            onInput={(e) => pick.onChange((e.target as WaCheckbox).checked)}
          >
            Compile it
          </wa-checkbox>
        )}
      </div>
    </li>
  );
}

/**
 * Effects says what a run would hold while it stands paused, and what no rollback takes back: the tables its source
 * writes to or locks, the sessions it takes, and how long it is kept when the app is gone.
 */
export function Effects({ check, limit }: { check: CheckDebugResponse; limit?: number }) {
  const abandoned = check.abandonedLimit ? Number(check.abandonedLimit.seconds) * 1000 : 0;
  const byTable = new Map<string, { name: string; writes: Set<string>; units: Set<string> }>();
  for (const t of check.tables) {
    const name = t.schema === "" ? t.name : `${t.schema}.${t.name}`;
    const entry = byTable.get(name) ?? { name, writes: new Set(), units: new Set() };
    t.writes.forEach((w) => entry.writes.add(w));
    if (t.unit?.name) {
      entry.units.add(t.unit.name);
    }
    byTable.set(name, entry);
  }
  const tables = [...byTable.values()];
  return (
    <div className="debug-effects">
      {check.commitsItself ? (
        <p className="debug-effects-warn">
          It ends its own transactions, so it runs outside one: what it writes is committed as it
          goes, and there is nothing to roll back at its end.
        </p>
      ) : tables.length > 0 ? (
        <>
          <p className="stage-note">
            It runs in one transaction, which keeps its locks while it stands paused. Its source
            writes to or locks:
          </p>
          <ul className="debug-tables">
            {tables.map((t) => (
              <li key={t.name}>
                <span className="mono debug-table-name">{t.name}</span>
                <span className="debug-table-writes">
                  {[...t.writes].map((w) => (
                    <span key={w} className="chip chip-quiet">
                      {w}
                    </span>
                  ))}
                </span>
                {t.units.size > 0 && (
                  <span className="debug-table-unit">in {listOf([...t.units])}</span>
                )}
              </li>
            ))}
          </ul>
        </>
      ) : (
        <p className="stage-note">
          It runs in one transaction, which keeps its locks while it stands paused. Its source names
          no table that it writes to or locks.
        </p>
      )}
      {check.moreTables !== "" && <p className="stage-note">{sentence(check.moreTables)}</p>}
      {!check.commitsItself && (
        <p className="stage-note">
          At its end you keep what it wrote or roll it back.{" "}
          {leavesSays(check.notUndone) && <strong>{leavesSays(check.notUndone)}</strong>}
        </p>
      )}
      {limit !== undefined && limit > 0 && (
        <p className="stage-note">
          Once it has stood paused for {minutesText(limit)}, it is stopped
          {check.commitsItself ? "" : " and rolled back"}.
        </p>
      )}
      <p className="stage-note">
        {check.connections > 1 &&
          `It takes ${check.connections} of the server's connections while it runs. `}
        {abandoned > 0 &&
          `Should the app be closed or lose the database, the run ends within ${minutesText(abandoned)}.`}
      </p>
    </div>
  );
}
