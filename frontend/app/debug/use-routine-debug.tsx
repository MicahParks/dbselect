import { faArrowDownToBracket } from "@fortawesome/sharp-solid-svg-icons/faArrowDownToBracket";
import { faArrowUpFromBracket } from "@fortawesome/sharp-solid-svg-icons/faArrowUpFromBracket";
import { faBug } from "@fortawesome/sharp-solid-svg-icons/faBug";
import { faCheck } from "@fortawesome/sharp-solid-svg-icons/faCheck";
import { faClock } from "@fortawesome/sharp-solid-svg-icons/faClock";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faRotateLeft";
import { faShare } from "@fortawesome/sharp-solid-svg-icons/faShare";
import { faStop } from "@fortawesome/sharp-solid-svg-icons/faStop";
import { durationMs } from "@bufbuild/protobuf/wkt";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { type RefObject, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import type { Tool } from "~/components/toolbar";
import type { SqlEditorHandle } from "~/editor/sql-editor";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import {
  type CheckDebugResponse,
  DebugEndReason,
  type DebugProblem,
  DebugStep,
  type DebugUnit,
  DebugUnitKind,
} from "~/gen/dbselect/v1/debug_pb";
import { type ArgumentValue, RoutinePart } from "~/gen/dbselect/v1/routine_pb";
import { debugClient, errorMessage } from "~/lib/api";
import { can, lacks } from "~/lib/engine";
import { identity } from "~/lib/session";
import { countOf, listOf } from "~/lib/text";
import { useAskWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { pushHistory } from "~/workspace/history";
import { runs } from "~/workspace/runs";
import { routineHref, tabHref } from "~/workspace/store";
import { tabPlace } from "~/workspace/tab-place";
import { breakpoints, useBreakpoints } from "./breakpoints";
import { Effects } from "./debug-panel";
import { gutterPoints } from "./debug-source";
import type { GutterState } from "./gutter";
import { type Point, routineUnit, sentence, type UnitRef, unitKey } from "./model";
import { useDebugOptions } from "./options";
import { debugCheckQuery, debugSourceQuery } from "./queries";
import { debugs, type Live, useDebug } from "./store";

type Part = "source" | "body";

/** JUST_ENDED is how long after a run's end, in milliseconds, Run and Debug take no press: one meant to continue it. */
const JUST_ENDED = 600;

/** RoutineDebugOptions is what a routine's tab gives its debugger. */
export interface RoutineDebugOptions {
  tabId: string;
  schema: string;
  /** routineId is the tab's routine, a package where it shows one, and name what the tab calls it. */
  routineId: string;
  name: string;
  part: Part;
  setPart: (part: Part) => void;
  /** held is the part's text as the database has it, and drafted what is typed over it, if anything is. */
  held: string;
  drafted: string | undefined;
  /** target is the routine a run calls: its id and how its call is titled, or undefined where none is picked. */
  target: { id: string; title: string } | undefined;
  values: () => ArgumentValue[];
  /** sql is the call as the tab writes it. */
  sql: string;
  /** runWhy says why the routine cannot be run at all, and unsaved that the tab holds edits the database lacks. */
  runWhy: string;
  unsaved: boolean;
  /** ready checks the arguments as Run does, and shows the first that is missing. */
  ready: () => boolean;
  /** show picks a tab of the lower panel, and watching says its Debugger tab is the one in sight. */
  show: (name: string) => void;
  watching: boolean;
  /** runId is the tab's last run, a debugged one or not. */
  runId: string | undefined;
  editor: RefObject<SqlEditorHandle | null>;
}

/** RoutineDebug is a routine's debugger as its tab draws it. */
export interface RoutineDebug {
  /** supported is false on an engine dbSelect steps through no routine of. */
  supported: boolean;
  /** live is the tab's debugging, going or ended and not yet dismissed; going is one that has not ended. */
  live: Live | undefined;
  going: Live | undefined;
  /** unit is the code the tab's editor shows. */
  unit: UnitRef;
  /** tool is Debug, for the routine's toolbar. */
  tool: Tool;
  why: string;
  starting: boolean;
  /** gutter, onBreakpoint, and onBreakpointLines are the editor's, where the engine is supported. */
  gutter: GutterState | undefined;
  onBreakpoint: (line: number) => void;
  onBreakpointLines: (lines: Map<string, number>) => void;
  /** justEnded is true for a moment after a run's end: a click meant to continue it must not run the routine. */
  justEnded: () => boolean;
  /** says is the latest thing to read out, and say reads one out. */
  says: string;
  say: (said: string) => void;
  check: ReturnType<typeof useQuery<CheckDebugResponse>>;
  limit: number | undefined;
  setLimit: (ms: number) => void;
  start: () => void;
  prepare: (problems: DebugProblem[]) => void;
  putBack: (units: DebugUnit[]) => void;
  openSql: (sql: string) => void;
  openPoint: (p: Point) => void;
  dismiss: () => void;
}

/**
 * useRoutineDebug is the debugger of a routine's tab: its breakpoints in the editor's gutter, what is asked before a
 * run starts, the keys that step it, and its commands in the palette.
 */
export function useRoutineDebug(options: RoutineDebugOptions): RoutineDebug {
  const { tabId, schema, routineId, part, held, drafted, target, sql, editor } = options;
  const { connection, store } = useWorkspace();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const askWrite = useAskWrite();
  const kept = identity(connection);
  const place = tabPlace(connection.id, tabId);
  const live = useDebug(place);
  const going = live && live.phase !== "ended" ? live : undefined;
  const supported = can(connection, Capability.DEBUG_ROUTINES);
  const prefs = useDebugOptions();
  const [said, setSaid] = useState("");
  const [limit, setLimit] = useState<number>();
  const [starting, setStarting] = useState(false);

  const body = part === "body";
  const source = useQuery({
    ...debugSourceQuery(connection.id, routineUnit(schema, routineId, body, "")),
    enabled: supported,
  });
  const unitName = source.data?.unit?.name || `${schema}.${options.name}`;
  const unit = useMemo(
    () => routineUnit(schema, routineId, body, unitName),
    [schema, routineId, body, unitName],
  );
  const lines = drafted === undefined ? source.data?.lines : undefined;
  const points = useBreakpoints(kept);
  const gutter = useMemo(
    (): GutterState | undefined =>
      supported
        ? { points: gutterPoints(points, unit), stand: null, breakable: lines ?? null }
        : undefined,
    [supported, points, unit, lines],
  );

  // A breakpoint follows its line through an edit: kept there when the edit is saved, put back when it is discarded.
  const typed = useRef<Partial<Record<Part, string>>>({});
  useEffect(() => {
    if (!supported) {
      return;
    }
    const before = typed.current[part];
    if (drafted !== undefined) {
      if (before === undefined) {
        breakpoints.hold(kept, unit);
      }
      typed.current[part] = drafted;
    } else if (before !== undefined) {
      typed.current[part] = undefined;
      if (before === held) {
        breakpoints.settle(kept, unit);
      } else {
        breakpoints.restore(kept, unit);
      }
    }
  }, [supported, kept, unit, part, drafted, held]);

  const say = (text: string) => (debugs.going(place) ? debugs.tell(place, text) : setSaid(text));
  const check = useQuery({
    ...debugCheckQuery(connection.id, schema, target?.id ?? "", options.values),
    enabled: supported && options.watching && target !== undefined && !going,
  });

  // A run of the tab that is no debugger's takes the place of what the last debugger left said.
  const stale = live?.phase === "ended" && options.runId !== live.queryId;
  useEffect(() => {
    if (stale) {
      debugs.dismiss(place);
    }
  }, [stale, place]);

  const why = !supported
    ? lacks(connection, Capability.DEBUG_ROUTINES)
    : options.runWhy ||
      (options.unsaved
        ? "Save or discard your edits first: the debugger steps through the source the database holds."
        : "");

  const endedAt = useRef(0);
  const justEnded = () => Date.now() - endedAt.current < JUST_ENDED;
  const launch = (
    checked: CheckDebugResponse,
    pause: number,
    writesConfirmed: boolean,
    noTransaction: boolean,
  ) => {
    if (!target) {
      return;
    }
    setSaid("");
    const started = debugs.start({
      connectionId: connection.id,
      tabId,
      identity: kept,
      name: options.name,
      sql,
      call: {
        what: { case: "routine", value: { schema, id: target.id, values: options.values() } },
      },
      check: checked,
      stopAtStart: prefs.stopAtStart,
      stopOnExceptions: prefs.stopOnExceptions && !checked.support?.stopOnExceptionsUnsupported,
      limit: pause,
      writesConfirmed,
      noTransaction,
    });
    options.show("debugger");
    void started.then(({ asks }) => {
      if (asks) {
        ask(checked, pause, noTransaction);
        return;
      }
      const ended = debugs.get(place)?.ended?.reason;
      if (ended === DebugEndReason.RETURNED || ended === DebugEndReason.FAILED) {
        const run = runs.get(place);
        pushHistory(kept, {
          sql,
          at: Date.now(),
          ok: ended === DebugEndReason.RETURNED,
          durationMs: Number(run?.durationMs ?? 0),
        });
      }
    });
  };

  const ask = (checked: CheckDebugResponse, pause: number, noTransaction: boolean) =>
    askWrite({
      title: `Debug ${target?.title ?? options.name}`,
      confirmLabel: "Debug",
      danger: noTransaction,
      lead: noTransaction
        ? "It ends its own transactions, so the debugger runs it outside one. What it writes is committed as it goes: stopping it takes nothing back. This will run:"
        : `The routine may write to ${connection.database || schema}. The debugger runs it in a transaction that stays open while it stands paused. This will run:`,
      statements: [sql],
      details: <Effects check={checked} limit={pause} />,
      run: () => launch(checked, pause, true, noTransaction),
    });

  const start = () => {
    // A key or a click meant for a run that has just ended starts no other.
    if (going || starting || why !== "" || !target || justEnded()) {
      return;
    }
    if (!options.ready()) {
      return;
    }
    setStarting(true);
    queryClient
      .fetchQuery({
        ...debugCheckQuery(connection.id, schema, target.id, options.values),
        staleTime: 0,
      })
      .then(
        (checked) => {
          const blocking = checked.problems.filter((p) => p.blocks);
          if (blocking.length > 0) {
            options.show("debugger");
            const text = `Not started: ${countOf(blocking.length, "thing")} ${blocking.length === 1 ? "stands" : "stand"} in the way. ${sentence(blocking[0]!.message)}`;
            setSaid(text);
            notify(text, "warning", 6000);
            return;
          }
          const pause = limit ?? (checked.pauseLimit ? durationMs(checked.pauseLimit) : 0);
          if (checked.commitsItself) {
            ask(checked, pause, true);
          } else if (connection.confirmWrites) {
            ask(checked, pause, false);
          } else {
            launch(checked, pause, false, false);
          }
        },
        (error: unknown) => {
          options.show("debugger");
          notify(`Not started. ${sentence(errorMessage(error))}`, "danger", 8000);
        },
      )
      .finally(() => setStarting(false));
  };

  // The lower panel follows the run: its results once it has returned.
  const phase = live?.phase;
  useEffect(() => {
    if (phase === "returned") {
      const run = runs.get(place);
      options.show(
        run?.statements[0]?.results.length ? `r${run.statements[0].results[0]!.result}` : "output",
      );
    }
  }, [phase, place]);

  // The editor comes back where the run last stood in it, with the keyboard if the bar that is gone had it.
  const stood = live?.frames.find((f) => f.unit && unitKey(f.unit) === unitKey(unit))?.line;
  const last = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (phase === "ended" && last.current !== undefined && last.current !== "ended") {
      endedAt.current = Date.now();
      requestAnimationFrame(() => {
        if (stood) {
          editor.current?.revealLine(stood);
        }
        if (document.activeElement === document.body) {
          editor.current?.focus();
        }
      });
    }
    last.current = phase;
  }, [phase, stood, editor]);

  // The keys a debugger is stepped with, wherever in the tab the focus is, a dialog's excepted.
  const keys = useRef({ start });
  keys.current = { start };
  useEffect(() => {
    if (!supported) {
      return;
    }
    const onKey = (event: KeyboardEvent) => {
      if (event.ctrlKey || event.metaKey || event.altKey || event.defaultPrevented) {
        return;
      }
      if ((event.target as Element | null)?.closest?.("wa-dialog, wa-drawer")) {
        return;
      }
      const now = debugs.going(place);
      const key = event.shiftKey ? `Shift+${event.key}` : event.key;
      const step = (to: DebugStep) => () => void debugs.resume(place, to);
      const act = now
        ? {
            F5: step(DebugStep.CONTINUE),
            "Shift+F5": () => void debugs.end(place),
            F10: step(DebugStep.OVER),
            F11: step(DebugStep.INTO),
            "Shift+F11": now.check.support?.stepOutUnsupported ? () => {} : step(DebugStep.OUT),
          }[key]
        : { F5: () => keys.current.start() }[key];
      if (act) {
        event.preventDefault();
        if (!event.repeat) {
          act();
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [supported, place]);

  // What happens while the tab is in sight is said in it, and what happens out of sight by a toast.
  useEffect(() => {
    debugs.watched(place, true);
    return () => debugs.watched(place, false);
  }, [place]);

  const changeUnits = (units: DebugUnit[], putBack: boolean) => {
    const request = { connectionId: connection.id, units, putBack };
    const names = listOf(units.map((u) => u.name));
    debugClient.prepareDebug({ ...request, validateOnly: true }).then(
      (planned) =>
        askWrite({
          title: putBack ? "Put back as compiled before" : "Compile for debugging",
          confirmLabel: putBack ? "Put back" : "Compile",
          lead: putBack
            ? `${names} ${units.length === 1 ? "is" : "are"} compiled again as before the debugger. This will run:`
            : `A breakpoint holds in ${names} only once ${units.length === 1 ? "it is" : "they are"} compiled for debugging. This will run:`,
          statements: planned.statements,
          details: planned.effects.length > 0 && (
            <ul className="debug-effects-list">
              {planned.effects.map((effect, i) => (
                <li key={i}>{sentence(effect)}</li>
              ))}
            </ul>
          ),
          run: () =>
            void debugClient.prepareDebug({ ...request, validateOnly: false }).then(
              () => {
                notify(putBack ? "Put back as compiled before" : "Compiled for debugging");
                void queryClient.invalidateQueries({ queryKey: ["relation", connection.id] });
                void check.refetch();
              },
              (error: unknown) =>
                notify(
                  `${putBack ? "Not put back" : "Not compiled"}. ${sentence(errorMessage(error))}`,
                  "danger",
                  8000,
                ),
            ),
        }),
      (error: unknown) =>
        notify(
          `The statements could not be written. ${sentence(errorMessage(error))}`,
          "danger",
          8000,
        ),
    );
  };

  const openPoint = (p: Point) => {
    if (p.unit.schema === schema && p.unit.id === routineId) {
      options.setPart(p.unit.part === RoutinePart.BODY ? "body" : "source");
      // The other part's editor is made by the next render.
      requestAnimationFrame(() => editor.current?.revealLine(p.line));
    } else if (p.unit.kind === DebugUnitKind.ROUTINE) {
      void navigate(routineHref(connection.id, p.unit.schema, p.unit.id));
    }
  };

  const tool: Tool = {
    id: "debug",
    label: "Debug",
    icon: faBug,
    disabled: why !== "",
    loading: starting,
    why: why || "Step through it line by line",
    hint: "F5",
    appearance: "outlined",
    onSelect: start,
  };

  useCommands((): Command[] => {
    const now = debugs.going(place);
    const group = "Debugger";
    const command = (
      id: string,
      label: string,
      icon: Command["icon"],
      detail: string | undefined,
      run: () => void,
    ): Command => ({
      id: `debug:${id}`,
      group,
      label,
      detail,
      icon,
      keywords: "debugger step",
      run,
    });
    if (!now) {
      return why === "" ? [command("start", `Debug ${options.name}`, faBug, "F5", start)] : [];
    }
    if (now.phase === "returned") {
      return [
        command("rollback", "Roll back what it wrote", faRotateLeft, undefined, () => {
          void debugs.end(place, false);
        }),
        command("keep", "Keep what it wrote", faCheck, undefined, () => {
          void debugs.end(place, true);
        }),
        command("extend", "More time", faClock, undefined, () => void debugs.extend(place)),
      ];
    }
    const step = (to: DebugStep) => () => void debugs.resume(place, to);
    return [
      ...(now.phase === "paused"
        ? [
            command("continue", "Continue", faPlay, "F5", step(DebugStep.CONTINUE)),
            command("over", "Step over", faShare, "F10", step(DebugStep.OVER)),
            command("into", "Step into", faArrowDownToBracket, "F11", step(DebugStep.INTO)),
            ...(now.check.support?.stepOutUnsupported
              ? []
              : [
                  command(
                    "out",
                    "Step out",
                    faArrowUpFromBracket,
                    "Shift+F11",
                    step(DebugStep.OUT),
                  ),
                ]),
            command("extend", "More time", faClock, undefined, () => void debugs.extend(place)),
          ]
        : []),
      command("stop", "Stop debugging", faStop, "Shift+F5", () => void debugs.end(place)),
    ];
  });

  return {
    supported,
    live,
    going,
    unit,
    tool,
    why,
    starting,
    gutter,
    justEnded,
    onBreakpoint: (line) => say(breakpoints.toggle(kept, unit, line, lines)),
    onBreakpointLines: (moved) => breakpoints.reline(kept, unit, moved),
    says: live ? live.says : said,
    say,
    check,
    limit,
    setLimit,
    start,
    prepare: (problems) =>
      changeUnits(problems.flatMap((p) => (p.unit ? [p.unit] : [])).filter(distinct), false),
    putBack: (units) => changeUnits(units, true),
    openSql: (text) => void navigate(tabHref(connection.id, store.newQueryTab(text))),
    openPoint,
    dismiss: () => debugs.dismiss(place),
  };
}

/** distinct keeps the first of each unit. */
function distinct(unit: DebugUnit, index: number, units: DebugUnit[]): boolean {
  return units.findIndex((u) => unitKey(u) === unitKey(unit)) === index;
}
