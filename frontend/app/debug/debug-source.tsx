import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faFileCode } from "@fortawesome/sharp-solid-svg-icons/faFileCode";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { SqlEditor, type SqlEditorHandle } from "~/editor/sql-editor";
import { useWorkspace } from "~/workspace/context";
import { breakpoints, useBreakpoints } from "./breakpoints";
import { useStanding } from "./debug-bar";
import type { GutterPoint, GutterState } from "./gutter";
import {
  conditionSays,
  frameName,
  lineOf,
  type Point,
  pointSays,
  refOf,
  sentence,
  type UnitRef,
  unitKey,
} from "./model";
import { debugSourceQuery } from "./queries";
import { debugs, type Live } from "./store";

const nothing = () => {};

/** gutterPoints are a unit's breakpoints as its gutter draws them. */
export function gutterPoints(points: Point[], unit: UnitRef): GutterPoint[] {
  const key = unitKey(unit);
  return points
    .filter((p) => unitKey(p.unit) === key)
    .map((p) => ({
      id: p.id,
      line: p.line,
      mark: p.disabled ? "off" : p.said?.state === "moved" ? "moved" : (p.said?.state ?? "set"),
      when: p.condition !== undefined,
      says: [
        `Breakpoint on line ${p.line}`,
        p.condition ? `Stops only when ${conditionSays(p.condition)}` : "",
        pointSays(p).replace(/\.$/, ""),
      ]
        .filter(Boolean)
        .join(". "),
    }));
}

/**
 * DebugSource is the source a debugged routine stands in, in the editor's place: the frame that is picked, with its
 * line marked, and over it the way back along the stack once the routine has called another.
 */
export function DebugSource({
  live,
  home,
  onSaid,
}: {
  live: Live;
  /** home is the tab's own unit, shown until the run's first stop. */
  home: UnitRef;
  onSaid: (said: string) => void;
}) {
  const { connection, traits } = useWorkspace();
  const standing = useStanding(live);
  const frame = live.frames.find((f) => f.index === live.frame) ?? live.frames[0];
  const unit = frame ? (frame.unit ? refOf(frame.unit) : undefined) : home;
  const source = useQuery({
    ...debugSourceQuery(connection.id, unit ?? home),
    enabled: unit !== undefined,
  });
  // What is here may be older than the run, and is read once more: what then still differs was replaced under the run.
  const version = unit && frame?.version;
  const differs = Boolean(version && source.data && source.data.version !== version);
  const reread = useRef("");
  const { refetch } = source;
  useEffect(() => {
    if (differs && version && reread.current !== version) {
      reread.current = version;
      void refetch();
    }
  }, [differs, version, refetch]);
  const replaced =
    (differs && !source.isFetching) ||
    Boolean(unit && frame && !frame.version && source.data?.source);
  const points = useBreakpoints(live.identity);
  const text = unit ? source.data?.source : frame?.source;
  const lines = unit && !replaced ? source.data?.lines : undefined;
  const line = differs || replaced ? 0 : (frame?.line ?? 0);
  const waits = frame !== undefined && frame.index !== 0;
  const gutter = useMemo(
    (): GutterState => ({
      points: unit ? gutterPoints(points, unit) : [],
      stand: standing && line > 0 ? { line, waits } : null,
      breakable: lines ?? [],
    }),
    [points, unit && unitKey(unit), standing, line, waits, lines],
  );
  // A run started from a control that is gone by its first stop leaves the keyboard nowhere: it goes to the source.
  const editor = useRef<SqlEditorHandle>(null);
  const stopped = live.stops > 0;
  useEffect(() => {
    const active = document.activeElement as HTMLElement | null;
    if (stopped && (!active || active === document.body || !active.checkVisibility())) {
      editor.current?.focus();
    }
  }, [stopped]);
  const toggle = (at: number) => {
    if (unit && !replaced) {
      onSaid(breakpoints.toggle(live.identity, unit, at, lines));
    }
  };

  return (
    <>
      {live.frames.length > 1 && (
        <nav className="debug-crumbs" aria-label="Call stack">
          <ol>
            {[...live.frames].reverse().map((f) => (
              <li key={f.index}>
                {f.index !== live.frames.at(-1)?.index && (
                  <FontAwesomeIcon icon={faChevronRight} className="debug-crumb-rule" />
                )}
                <button
                  type="button"
                  className="debug-crumb"
                  aria-current={f.index === frame?.index ? "location" : undefined}
                  title={
                    f.index === 0
                      ? `Where it stands: ${lineOf(f)}`
                      : `Where it called from: ${lineOf(f)}`
                  }
                  onClick={() => debugs.selectFrame(live.place, f.index)}
                >
                  <span className="mono truncate">{frameName(f)}</span>
                  {f.line > 0 && <span className="debug-crumb-line">{f.line}</span>}
                </button>
              </li>
            ))}
          </ol>
        </nav>
      )}
      {unit && source.data?.undebuggable ? (
        <p className="debug-line">{sentence(source.data.undebuggable)}</p>
      ) : null}
      {unit && replaced ? (
        <p className="debug-line">
          {unit.name} was replaced while it was being debugged, so the line it stands on is not
          marked. Stop, and debug it again to follow it.
        </p>
      ) : null}
      {unit && source.isPending ? (
        <div className="pane-state">
          <Busy>Reading the source of {unit.name}…</Busy>
        </div>
      ) : unit && source.error ? (
        <div className="pane-state">
          <ErrorCallout
            title={`The source of ${unit.name} could not be read`}
            error={source.error}
            onRetry={() => void source.refetch()}
            retrying={source.isFetching}
          />
        </div>
      ) : !text ? (
        <div className="pane-state">
          <EmptyState icon={faFileCode} title="No source to show">
            {sentence(
              (unit && source.data?.unreadable) ||
                `${frameName(frame)} is at ${lineOf(frame) || "a place"} the database gives no source for`,
            )}
          </EmptyState>
        </div>
      ) : (
        <SqlEditor
          key={unit ? `${unitKey(unit)} ${source.data?.version}` : `frame ${frame?.index}`}
          ref={editor}
          dialect={traits?.editorDialect ?? ""}
          formatDialect=""
          value={text}
          onChange={nothing}
          onRun={nothing}
          onFormat={nothing}
          onSave={nothing}
          readOnly
          gutter={gutter}
          onBreakpoint={toggle}
        />
      )}
    </>
  );
}
