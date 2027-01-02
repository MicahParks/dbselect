import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faArrowDownToBracket } from "@fortawesome/sharp-solid-svg-icons/faArrowDownToBracket";
import { faArrowUpFromBracket } from "@fortawesome/sharp-solid-svg-icons/faArrowUpFromBracket";
import { faCheck } from "@fortawesome/sharp-solid-svg-icons/faCheck";
import { faLockKeyhole } from "@fortawesome/sharp-solid-svg-icons/faLockKeyhole";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faRotateLeft";
import { faShare } from "@fortawesome/sharp-solid-svg-icons/faShare";
import { faStop } from "@fortawesome/sharp-solid-svg-icons/faStop";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useRef, useState } from "react";

import { Busy } from "~/components/feedback";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { DebugStep } from "~/gen/dbselect/v1/debug_pb";
import { errorMessage } from "~/lib/api";
import { useLasting } from "~/lib/lasting";
import { useNarrow } from "~/lib/narrow";
import {
  frameName,
  leavesSays,
  lineOf,
  minutesText,
  passedSays,
  reasonSays,
  sentence,
  timeLeft,
  unjudgedSays,
  waitersSay,
} from "./model";
import { debugs, holdersWaiting, type Live } from "./store";

/** SETTLED is how long a step may take, in milliseconds, before the bar says the routine is running. */
const SETTLED = 400;

/** SOON is the time left, in milliseconds, under which the end of a pause is said aloud. */
const SOON = 60_000;

/**
 * useStanding says whether the run stands where it last stopped, as far as the screen shows: a step that comes
 * straight to the next line never draws the routine as running in between.
 */
export function useStanding(live: Live): boolean {
  const away = useLasting(live.phase === "running" && live.stops > 0, SETTLED);
  return live.phase === "paused" || (live.phase === "running" && live.stops > 0 && !away);
}

/** useNow is the time, each second while on. */
function useNow(on: boolean): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!on) {
      return;
    }
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [on]);
  return now;
}

/**
 * DebugBar takes the toolbar's place while a routine is debugged: what moves it on and what stops it, then where it
 * stands and why, and how long it may stand there. Once it has returned the bar asks what becomes of what it wrote.
 */
export function DebugBar({ live, onShowLocks }: { live: Live; onShowLocks: () => void }) {
  const { place } = live;
  const bar = useRef<HTMLDivElement>(null);
  const narrow = useNarrow(bar, 40);
  const standing = useStanding(live);
  const paused = live.phase === "paused" && !live.resuming && !live.ending;
  const returned = live.phase === "returned";
  const support = live.check.support;
  const idle = standing ? "" : "It is running.";
  const step = (to: DebugStep) => () => void debugs.resume(place, to);

  const over = returned ? "It has returned: keep what it wrote, or roll it back." : "";
  const items: ToolbarItem[] = [
    {
      id: "continue",
      label: "Continue",
      icon: faPlay,
      place: "pinned",
      variant: "brand",
      appearance: "accent",
      disabled: !standing || live.ending !== undefined,
      why: over || idle || "Run to the next breakpoint, or to its end",
      hint: "F5",
      onSelect: step(DebugStep.CONTINUE),
    },
    {
      id: "over",
      label: "Step over",
      icon: faShare,
      place: "pinned",
      iconOnly: narrow,
      disabled: !standing || live.ending !== undefined,
      why: over || idle || "Run this line, and what it calls, to the next line",
      hint: "F10",
      onSelect: step(DebugStep.OVER),
    },
    {
      id: "into",
      label: "Step into",
      icon: faArrowDownToBracket,
      place: "pinned",
      iconOnly: narrow,
      disabled: !standing || live.ending !== undefined,
      why: over || idle || "Go into the routine this line calls",
      hint: "F11",
      onSelect: step(DebugStep.INTO),
    },
    {
      id: "out",
      label: "Step out",
      icon: faArrowUpFromBracket,
      place: "pinned",
      iconOnly: narrow,
      disabled: !standing || live.ending !== undefined || !!support?.stepOutUnsupported,
      why:
        (support?.stepOutUnsupported && sentence(support.stepOutUnsupported)) ||
        over ||
        idle ||
        "Run to where this routine was called",
      hint: "Shift+F11",
      onSelect: step(DebugStep.OUT),
    },
    {
      id: "stop",
      label: "Stop",
      icon: faStop,
      place: "pinned",
      iconOnly: narrow,
      variant: "danger",
      appearance: "outlined",
      disabled: returned || live.ending !== undefined,
      loading: live.ending === "stop",
      why:
        over ||
        (live.noTransaction
          ? "End it here. What it has committed stays"
          : "End it here, and roll back what it wrote"),
      hint: "Shift+F5",
      onSelect: () => void debugs.end(place),
    },
  ];

  const waiting = holdersWaiting(live.holds);
  const top = live.frames[0];
  return (
    <div
      ref={bar}
      className="debug-bar"
      data-phase={live.ending ? "ending" : standing ? "paused" : live.phase}
      data-waits={paused || returned ? "true" : undefined}
    >
      <Toolbar label="Debugger" className="query-toolbar debug-steps" items={items} />
      <div className="debug-state">
        {live.ending ? (
          <Busy timed={false}>
            {live.ending === "keep"
              ? "Committing what it wrote…"
              : live.ending === "rollback"
                ? "Rolling back what it wrote…"
                : "Stopping…"}
          </Busy>
        ) : returned ? (
          <>
            <span className="chip chip-block">returned</span>
            <span className="debug-state-words">
              <strong>Keep what it wrote, or roll it back?</strong>{" "}
              {leavesSays(live.notUndone) || "Nothing is committed until you keep it."}
            </span>
            <span className="debug-ends">
              <wa-button
                size="s"
                variant="neutral"
                appearance="accent"
                onClick={() => void debugs.end(place, false)}
              >
                <span slot="start">
                  <FontAwesomeIcon icon={faRotateLeft} />
                </span>
                Roll back
              </wa-button>
              <wa-button
                size="s"
                variant="neutral"
                appearance="outlined"
                onClick={() => void debugs.end(place, true)}
              >
                <span slot="start">
                  <FontAwesomeIcon icon={faCheck} />
                </span>
                Keep
              </wa-button>
            </span>
          </>
        ) : standing ? (
          <>
            <span className="chip chip-block">paused</span>
            <span className="debug-state-words">
              <strong>{lineOf(top) || "Paused"}</strong>
              {top && !narrow && (
                <>
                  {" "}
                  of <span className="mono">{frameName(top)}</span>
                </>
              )}
              {reasonSays(live.reason) !== "" && (
                <span className="debug-state-why"> {reasonSays(live.reason)}</span>
              )}
            </span>
          </>
        ) : live.phase === "starting" ? (
          <Busy>Starting the debugger…</Busy>
        ) : live.waiting !== "" ? (
          <>
            <span className="chip chip-warning">
              <FontAwesomeIcon icon={faLockKeyhole} />
              waiting
            </span>
            <span className="debug-state-words">
              <strong>for a lock that {live.waiting} holds.</strong> It goes on when that session
              commits or rolls back.
            </span>
          </>
        ) : (
          <>
            <span className="chip">running</span>
            <Busy>to its next breakpoint, or its end…</Busy>
            {live.passed > 0 && (
              <span className="debug-state-words debug-passed">{passedSays(live.passed)}</span>
            )}
          </>
        )}
        <Clock live={live} narrow={narrow} />
      </div>
      {live.exception && standing && (
        <p className="debug-line debug-line-danger">
          <span className="chip chip-danger">exception</span>{" "}
          <span className="mono">{live.exception.message}</span>
        </p>
      )}
      {live.unjudged.length > 0 && standing && (
        <p className="debug-line">{unjudgedSays(live.unjudged)}</p>
      )}
      {live.refused !== "" && standing && (
        <p className="debug-line">Still paused. {sentence(live.refused)}</p>
      )}
      {live.refusal && (
        <p className="debug-line debug-line-danger">
          {live.refusal.doing}. {sentence(errorMessage(live.refusal.error))}
        </p>
      )}
      {waiting > 0 && (
        <wa-callout variant="warning" size="s" className="debug-waiters" role="alert">
          <span slot="icon">
            <FontAwesomeIcon icon={faLockKeyhole} />
          </span>
          <div className="debug-waiters-row">
            <span className="debug-waiters-words">
              <strong>{waitersSay(waiting)}</strong> for what {live.name} holds, until it ends.
            </span>
            <wa-button size="s" appearance="outlined" onClick={onShowLocks}>
              Show what it holds
            </wa-button>
          </div>
        </wa-callout>
      )}
    </div>
  );
}

/** Clock is how long a paused run has before it is ended, and what gives it its whole time again. */
function Clock({ live, narrow }: { live: Live; narrow: boolean }) {
  const counts =
    live.endTime !== undefined &&
    !live.ending &&
    (live.phase === "paused" || live.phase === "returned");
  const now = useNow(counts);
  if (!counts || live.endTime === undefined) {
    return null;
  }
  const left = live.endTime - now;
  const soon = left < SOON;
  const ends =
    live.phase === "returned" ? "rolls back in" : live.noTransaction ? "stops in" : "ends in";
  return (
    <span className="debug-clock" data-soon={soon ? "true" : undefined}>
      <span
        className="debug-clock-words"
        title={`Once it has stood paused for ${minutesText(live.limit)}, it is stopped${live.noTransaction ? "" : " and rolled back"}, so that its locks are not held`}
      >
        {!narrow && <span className="debug-clock-ends">{ends} </span>}
        <span className="mono debug-clock-time">{timeLeft(live.endTime, now)}</span>
        {narrow && <span className="wa-visually-hidden"> left</span>}
      </span>
      <wa-button
        size="s"
        appearance={soon ? "accent" : "plain"}
        variant={soon ? "brand" : "neutral"}
        loading={live.extending}
        onClick={() => void debugs.extend(live.place)}
      >
        More time
      </wa-button>
      {soon && (
        <span className="wa-visually-hidden" role="alert">
          Less than a minute is left before {live.name} is stopped
          {live.noTransaction ? "" : " and rolled back"}. More time gives it{" "}
          {minutesText(live.limit)} again.
        </span>
      )}
    </span>
  );
}
