import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import "@awesome.me/webawesome-pro/dist/components/split-panel/split-panel.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSplitPanel from "@awesome.me/webawesome-pro/dist/components/split-panel/split-panel.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faChartNetwork } from "@fortawesome/sharp-solid-svg-icons/faChartNetwork";
import { faClone } from "@fortawesome/sharp-solid-svg-icons/faClone";
import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
import { faFileCode } from "@fortawesome/sharp-solid-svg-icons/faFileCode";
import { faFileLines } from "@fortawesome/sharp-solid-svg-icons/faFileLines";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faIndent } from "@fortawesome/sharp-solid-svg-icons/faIndent";
import { faLocationCrosshairs } from "@fortawesome/sharp-solid-svg-icons/faLocationCrosshairs";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faRotateLeft";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { type KeyboardEvent, type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { TabPanel, Tabs } from "~/components/tabs";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { ViewSwitch } from "~/components/view-switch";
import { DebugBar } from "~/debug/debug-bar";
import { DebugRun, Preflight } from "~/debug/debug-panel";
import { DebugSource } from "~/debug/debug-source";
import { DebugOutcome, DebugOutput } from "~/debug/outcome";
import { useRoutineDebug } from "~/debug/use-routine-debug";
import { canFormat } from "~/editor/format";
import { SqlEditor, type SqlEditorHandle } from "~/editor/sql-editor";
import { RoutineKind } from "~/gen/dbselect/v1/catalog_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { DependencyKind } from "~/gen/dbselect/v1/dependency_pb";
import { type CompileError, type RoutineDetails, RoutinePart } from "~/gen/dbselect/v1/routine_pb";
import { unheard } from "~/lib/api";
import { can, engineName, lacks } from "~/lib/engine";
import { own } from "~/lib/events";
import { useLasting } from "~/lib/lasting";
import { useMedia } from "~/lib/media";
import { usePersistedNumber } from "~/lib/persist";
import { catalogQuery, identity, routineQuery } from "~/lib/session";
import { formatCount } from "~/lib/text";
import { ReadFailure } from "~/table/read-failure";
import { useAskWrite } from "~/workspace/confirm-writes";
import { packageIcon, routineIcon } from "~/workspace/kind-icons";
import { useWorkspace } from "~/workspace/context";
import { pushHistory } from "~/workspace/history";
import { useQueryCompletion } from "~/workspace/query-completion";
import { QueryStatus } from "~/workspace/query-status";
import { type ResultRun, runs, type StatementRun, useRun } from "~/workspace/runs";
import { StatementView } from "~/workspace/statement-view";
import {
  type RoutineDraft,
  routineHref,
  type RoutineTab,
  routineTabId,
  tabHref,
  useTabs,
} from "~/workspace/store";
import { tabPlace } from "~/workspace/tab-place";
import { type ResultView, rowsText } from "~/workspace/views";
import { ArgumentForm } from "./argument-form";
import {
  callText,
  factsOf,
  type Fill,
  fillError,
  initialFills,
  signatureOf,
  valuesOf,
} from "./call";
import { RunMessages } from "./run-output";
import { useSaveRoutine } from "./use-save-routine";

type Part = "source" | "body";

const parts = [
  { view: "source" as const, label: "Spec", icon: faFileLines },
  { view: "body" as const, label: "Body", icon: faFileCode },
];

const kinds: Partial<Record<RoutineKind, string>> = {
  [RoutineKind.FUNCTION]: "function",
  [RoutineKind.PROCEDURE]: "procedure",
  [RoutineKind.AGGREGATE]: "aggregate",
  [RoutineKind.WINDOW]: "window function",
  [RoutineKind.PACKAGE]: "package",
};

function kindOf(r: RoutineDetails): string {
  return /^(event_)?trigger$/.test(r.returnType) ? "trigger function" : (kinds[r.kind] ?? "");
}

/** Head is the first row of a routine's tab: its name, what it is, and its arguments, which tell it from an overload. */
function Head({
  schema,
  name,
  icon = routineIcon,
  facts,
  children,
}: {
  schema: string;
  name: string;
  icon?: IconDefinition;
  facts?: string;
  children?: ReactNode;
}) {
  return (
    <header className="pane-head routine-head">
      <FontAwesomeIcon icon={icon} className="text-quiet" fixedWidth />
      <h1 className="pane-title mono" title={`${schema}.${name}`}>
        <span className="truncate">
          <span className="text-quiet">{schema}.</span>
          {name}
        </span>
      </h1>
      {children}
      {facts && <span className="routine-facts mono">{facts}</span>}
    </header>
  );
}

/**
 * RoutinePanel is a function's, a procedure's, or a package's tab: its source over what a run gives it and gives
 * back. call is the id of the package's routine to run.
 */
export function RoutinePanel({ schema, id, call }: { schema: string; id: string; call?: string }) {
  const { connection, store } = useWorkspace();
  const query = useQuery(routineQuery(connection.id, schema, id));
  const tab = useTabs(store).find((t) => t.id === routineTabId(schema, id));
  const routine = query.data?.routine;
  const title = routine && signatureOf(routine);
  useEffect(() => {
    if (title !== undefined) {
      store.openRoutine(schema, id, title);
    }
  }, [store, schema, id, title]);

  if (query.isPending || tab?.kind !== "routine") {
    return (
      <div className="tab-pane" data-busy="true" aria-busy="true">
        <Head schema={schema} name={tab?.kind === "routine" ? tab.title : id}>
          <Busy>Reading the source…</Busy>
        </Head>
        <div className="pane-scroll structure-scroll" aria-hidden="true">
          {["18rem", "26rem", "22rem", "14rem"].map((width) => (
            <wa-skeleton key={width} effect="sheen" style={{ width }}></wa-skeleton>
          ))}
        </div>
      </div>
    );
  }
  if (query.error || !routine) {
    return (
      <div className="tab-pane">
        <Head schema={schema} name={tab.title} />
        <Unread tab={tab} />
        <ReadFailure
          title="The source could not be read"
          query={query}
          gone="The database has no routine of this name now."
        />
      </div>
    );
  }
  return (
    <RoutineView
      tab={tab}
      routine={routine}
      call={call}
      reading={query.isFetching}
      onRead={() => void query.refetch()}
    />
  );
}

/** Unread keeps in reach what was typed over a routine that cannot be read now. */
function Unread({ tab }: { tab: RoutineTab }) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const typed = [tab.source, tab.body].flatMap((d) => (d ? [d.text] : [])).join("\n\n");
  if (typed === "") {
    return null;
  }
  return (
    <div className="pane-alert">
      <wa-callout variant="warning">
        <span slot="icon">
          <FontAwesomeIcon icon={faTriangleExclamation} />
        </span>
        <p className="routine-alert-line">Your edits to {tab.title} are still here, not saved.</p>
        <wa-button
          size="s"
          appearance="outlined"
          onClick={() => void navigate(tabHref(connection.id, store.newQueryTab(typed)))}
        >
          Open them in a query tab
        </wa-button>
      </wa-callout>
    </div>
  );
}

function RoutineView({
  tab,
  routine,
  call,
  reading,
  onRead,
}: {
  tab: RoutineTab;
  routine: RoutineDetails;
  call: string | undefined;
  reading: boolean;
  onRead: () => void;
}) {
  const { connection, store, traits } = useWorkspace();
  const navigate = useNavigate();
  const base = useId();
  const editor = useRef<SqlEditorHandle>(null);
  const beside = useMedia("(height < 30rem) and (width >= 40rem)");
  const [split, setSplit] = usePersistedNumber("dbselect.routineSplit", 50);
  const completion = useQueryCompletion();
  const askWrite = useAskWrite();

  const isPackage = routine.kind === RoutineKind.PACKAGE;
  const [part, setPart] = useState<Part>(isPackage && routine.body !== "" ? "body" : "source");
  const held = part === "body" ? routine.body : routine.source;
  const unreadable = part === "body" ? routine.bodyUnreadable : routine.unreadable;
  const draft = tab[part];
  const text = draft?.text ?? held;
  const unsaved = tab.source !== undefined || tab.body !== undefined;
  // What the database has now takes the place of what the editor holds, but never of what was typed.
  useEffect(() => {
    if (!draft) {
      editor.current?.setValue(held);
    }
  }, [draft, held]);
  const type = (next: string) => {
    const from = draft?.from ?? held;
    store.draftRoutine(tab.id, part, next === from ? undefined : { text: next, from });
  };

  const { save, saving, failure, dismiss } = useSaveRoutine(tab, routine, part);
  const locked = connection.readOnly
    ? "This session is read-only, so nothing is saved from it."
    : lacks(connection, Capability.ALTER_ROUTINES) || routine.uneditable;
  const saveWhy = locked || (draft ? "" : "Nothing is changed");
  const saveNow = (d: RoutineDraft | undefined) => {
    if (saveWhy === "" && d) {
      save(d);
    }
  };
  const failedHere = failure && failure.sent === text ? failure : null;

  const target = isPackage ? routine.routines.find((r) => r.id === call) : routine;
  const targetId = target?.id ?? "";
  const [filled, setFilled] = useState<{ id: string; fills: Fill[]; checked: boolean }>();
  const fills = filled?.id === targetId ? filled.fills : target ? initialFills(target) : [];
  const checked = filled?.id === targetId && filled.checked;
  const sql = target
    ? callText(connection.engine, target, fills, isPackage ? routine.name : undefined)
    : "";

  const run = useRun(tabPlace(connection.id, tab.id));
  const running = run?.status === "running";
  const waiting = useLasting(running);
  const [found] = useState(running ? undefined : run?.queryId);
  const [cancelling, setCancelling] = useState(false);
  useEffect(() => {
    if (!running) {
      setCancelling(false);
    }
  }, [running]);
  const statement = run?.statements[0];
  const [picked, setPicked] = useState<{ run?: string; name: string }>({ name: "arguments" });
  const results = statement?.results ?? [];
  const messages = run?.messages ?? [];
  // A run that ends shows what it gave: its first rows, else its output, and its failure first of all.
  const ended =
    run && !running ? (run.status === "done" && results.length > 0 ? "r0" : "output") : undefined;
  const wanted = picked.run === run?.queryId ? picked.name : (ended ?? picked.name);

  const invalid = routine.errors.some((e) => !e.warning);
  const runWhy =
    lacks(connection, Capability.RUN_ROUTINES) ||
    (target
      ? target.unrunnable || (invalid ? "It does not compile: fix its errors and save." : "")
      : "Pick one of the package's routines under Arguments.");
  const start = (writesConfirmed: boolean) => {
    if (!target) {
      return;
    }
    const request = { schema: tab.schema, id: target.id, values: valuesOf(target, fills), sql };
    void runs.startRoutine(tab.id, connection.id, request, writesConfirmed).then((done) => {
      if (done.asks) {
        askWrite({
          title: `Run ${signatureOf(target)}`,
          confirmLabel: "Run",
          lead: `The routine may write to ${connection.database || tab.schema}. This will run:`,
          statements: [sql],
          run: () => start(true),
        });
        return;
      }
      pushHistory(identity(connection), {
        sql,
        at: Date.now(),
        ok: done.status === "done",
        durationMs: Number(done.durationMs ?? 0),
      });
    });
  };
  /** ready says whether every argument is filled in as a call needs, and shows the first that is not. */
  const ready = () => {
    if (!target) {
      return false;
    }
    const missing = target.arguments.findIndex((a, i) => fills[i] && fillError(a, fills[i]) !== "");
    if (missing >= 0) {
      setFilled({ id: targetId, fills, checked: true });
      setPicked({ run: run?.queryId, name: "arguments" });
      requestAnimationFrame(() => document.getElementById(`${base}f${missing}`)?.focus());
      return false;
    }
    return true;
  };
  const execute = () => {
    if (!running && runWhy === "" && !debug.justEnded() && ready()) {
      start(false);
    }
  };
  const place = tabPlace(connection.id, tab.id);
  const debug = useRoutineDebug({
    tabId: tab.id,
    schema: tab.schema,
    routineId: tab.routineId,
    name: target?.name ?? routine.name,
    part,
    setPart,
    held,
    drafted: draft?.text,
    target: target && { id: target.id, title: signatureOf(target) },
    values: () => (target ? valuesOf(target, fills) : []),
    sql,
    runWhy,
    unsaved,
    ready,
    show: (name) => setPicked({ run: runs.get(place)?.queryId, name }),
    watching: wanted === "debugger",
    runId: run?.queryId,
    editor,
  });
  const debugging = debug.going !== undefined;

  const [asking, setAsking] = useState<"discard" | "read" | null>(null);
  const discard = () => {
    dismiss();
    store.draftRoutine(tab.id, "source", undefined);
    store.draftRoutine(tab.id, "body", undefined);
  };
  const readAgain = () => (unsaved ? setAsking("read") : onRead());
  const formats = canFormat(traits?.formatDialect ?? "") && text !== "";
  const format = () => {
    try {
      editor.current?.format();
      editor.current?.focus();
    } catch (err) {
      notify(`Not formatted. ${err instanceof Error ? err.message : String(err)}`, "warning", 6000);
    }
  };
  const copyCall = () =>
    void navigator.clipboard.writeText(sql).then(() => notify("Copied the call"));
  const openCall = () => void navigate(tabHref(connection.id, store.newQueryTab(sql)));

  const catalog = useQuery(catalogQuery(connection.id, false));
  const overloads =
    catalog.data?.schemas
      .find((s) => s.name === tab.schema)
      ?.routines.filter((r) => r.name === routine.name && r.id !== "") ?? [];

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (
      !(event.ctrlKey || event.metaKey) ||
      event.altKey ||
      (event.target as Element).closest(".cm-content, wa-dialog")
    ) {
      return;
    }
    if (event.key === "Enter") {
      event.preventDefault();
      execute();
    } else if (event.key.toLowerCase() === "s" && !event.shiftKey) {
      event.preventDefault();
      saveNow(draft);
    }
  };

  const reveal = (e: CompileError) => {
    const to = e.part === RoutinePart.BODY ? "body" : "source";
    const lines = (to === "body" ? routine.body : routine.source).split("\n");
    const line = Math.max(e.line, 1);
    const at =
      lines.slice(0, line - 1).reduce((n, l) => n + l.length + 1, 0) + Math.max(e.column - 1, 0);
    setPart(to);
    // The other part's editor is made by the next render.
    requestAnimationFrame(() => editor.current?.reveal(at));
  };

  const actions = {
    run: {
      id: "run",
      label: "Run",
      icon: faPlay,
      disabled: runWhy !== "",
      why: runWhy,
      hint: "Ctrl+Enter",
      onSelect: execute,
    },
    save: {
      id: "save",
      label: "Save",
      icon: faFloppyDisk,
      disabled: saveWhy !== "" || saving,
      why: saveWhy,
      hint: "Ctrl+S",
      onSelect: () => saveNow(draft),
    },
    format: {
      id: "format",
      label: "Format",
      icon: faIndent,
      disabled: !formats || locked !== "",
      why: formats ? locked : `${engineName(connection.engine)}: there is nothing here to format.`,
      hint: "Shift+Alt+F",
      onSelect: format,
    },
    read: { id: "read", label: "Read again", icon: faArrowsRotate, onSelect: readAgain },
    discard: {
      id: "discard",
      label: "Discard edits",
      icon: faRotateLeft,
      disabled: !unsaved,
      onSelect: () => setAsking("discard"),
    },
    copy: {
      id: "copy",
      label: "Copy the call",
      icon: faCopy,
      disabled: !target,
      onSelect: copyCall,
    },
    open: {
      id: "open",
      label: "Open the call in a query tab",
      icon: faTerminal,
      disabled: !target,
      onSelect: openCall,
    },
    graph: {
      id: "graph",
      label: "Dependency graph",
      icon: faChartNetwork,
      disabled: !can(connection, Capability.DEPENDENCIES),
      why: can(connection, Capability.DEPENDENCIES)
        ? "What uses it and what it uses, drawn"
        : `${engineName(connection.engine)}: dbSelect reads no dependencies here.`,
      onSelect: () =>
        void navigate(
          tabHref(
            connection.id,
            store.openDependencies({
              objectKind: isPackage
                ? DependencyKind.PACKAGE
                : routine.kind === RoutineKind.PROCEDURE
                  ? DependencyKind.PROCEDURE
                  : DependencyKind.FUNCTION,
              schema: tab.schema,
              name: routine.name,
              routineId: tab.routineId,
            }),
          ),
        ),
    },
  };
  useCommands((): Command[] =>
    Object.values(actions)
      .filter((a) => !("disabled" in a && a.disabled))
      .map((a) => ({
        id: `routine:${a.id}`,
        group: "This routine",
        label: a.label,
        detail: "hint" in a ? a.hint : undefined,
        icon: a.icon,
        run: a.onSelect,
      })),
  );
  const items: ToolbarItem[] = [
    {
      ...actions.run,
      place: "pinned",
      loading: waiting,
      variant: unsaved ? "neutral" : "brand",
      appearance: unsaved ? "outlined" : "accent",
    },
    {
      ...actions.save,
      keep: 9,
      loading: saving,
      variant: unsaved ? "brand" : "neutral",
      appearance: unsaved ? "accent" : "plain",
    },
    debug.supported ? { ...debug.tool, keep: 8 } : { ...debug.tool, place: "more" },
    { ...actions.format, keep: 4 },
    ...(isPackage
      ? [
          {
            id: "part",
            slot: <ViewSwitch label="Part" view={part} views={parts} onChange={setPart} />,
          },
        ]
      : []),
    ...(overloads.length > 1
      ? [
          {
            id: "overloads",
            label: "Overloads",
            icon: faClone,
            keep: 3,
            suffix: ` ${overloads.length}`,
            choices: overloads.map((r) => ({
              id: r.id,
              label: `(${r.arguments})`,
              checked: r.id === tab.routineId,
              onSelect: () => void navigate(routineHref(connection.id, tab.schema, r.id)),
            })),
          },
        ]
      : []),
    { ...actions.read, keep: 2, iconOnly: true, loading: reading },
    { ...actions.discard, place: "more" },
    { ...actions.copy, place: "more" },
    { ...actions.open, place: "more" },
    { ...actions.graph, place: "more" },
  ];

  const tabs = [
    { name: "arguments", label: "Arguments", count: target?.arguments.length },
    ...(debug.supported ? [{ name: "debugger", label: "Debugger" }] : []),
    { name: "output", label: "Output" },
    ...results.map((r) => ({
      name: `r${r.result}`,
      label: `${r.result + 1} ${rowsText(viewOf(statement!, r))}`,
    })),
    { name: "messages", label: "Messages", count: messages.length || undefined },
  ];
  const shown = tabs.some((t) => t.name === wanted) ? wanted : "arguments";

  return (
    <div className="tab-pane routine-pane" onKeyDown={onKeyDown}>
      <Head
        schema={tab.schema}
        name={routine.name}
        icon={isPackage ? packageIcon : routineIcon}
        facts={isPackage ? undefined : factsOf(routine)}
      >
        <span className="chip">{kindOf(routine)}</span>
        {routine.language !== "" && (
          <span className="chip chip-quiet chip-name">{routine.language}</span>
        )}
        {routine.extension !== "" && (
          <span className="chip chip-quiet chip-name">{routine.extension}</span>
        )}
        {unsaved && <span className="chip chip-highlight">unsaved</span>}
        {invalid && <span className="chip chip-danger">invalid</span>}
      </Head>
      {debug.going ? (
        <DebugBar
          live={debug.going}
          onShowLocks={() => {
            setPicked({ run: run?.queryId, name: "debugger" });
            requestAnimationFrame(() =>
              document.getElementById("debug-holds")?.scrollIntoView({ block: "nearest" }),
            );
          }}
        />
      ) : (
        <Toolbar
          label="Routine"
          className="query-toolbar"
          items={items}
          end={
            <QueryStatus
              waiting={waiting}
              cancelling={cancelling}
              onCancel={() => {
                setCancelling(true);
                void runs.cancel(tab.id, connection.id);
              }}
              settled={running || debug.live?.queryId === run?.queryId ? undefined : run}
              fresh={run?.queryId !== found}
            />
          }
        />
      )}
      <span className="wa-visually-hidden" role="status">
        {debug.says}
      </span>
      {debug.live?.phase === "ended" && (
        <DebugOutcome live={debug.live} onDismiss={debug.dismiss} />
      )}
      {failure && (
        <div className="pane-alert">
          <ErrorCallout
            title={
              failure.lost
                ? `${routine.name} is gone from the database: copy its old source from here`
                : unheard(failure.error)
                  ? "Whether it was saved is not known"
                  : "Nothing was saved"
            }
            error={failure.error}
          >
            {failedHere?.mark && (
              <wa-button
                size="s"
                appearance="outlined"
                onClick={() => editor.current?.reveal(failedHere.mark!.from)}
              >
                <span slot="start">
                  <FontAwesomeIcon icon={faLocationCrosshairs} />
                </span>
                Go to line {formatCount(text.slice(0, failedHere.mark.from).split("\n").length)}
              </wa-button>
            )}
            <wa-button size="s" appearance="plain" onClick={dismiss}>
              Dismiss
            </wa-button>
          </ErrorCallout>
        </div>
      )}
      {routine.errors.length > 0 && !failure && (
        <CompileErrors
          errors={routine.errors}
          invalid={invalid}
          onReveal={unsaved ? null : reveal}
        />
      )}
      <wa-split-panel
        className="query-split"
        orientation={beside ? "horizontal" : "vertical"}
        position={split}
        onwa-reposition={own((e) => setSplit((e.currentTarget as WaSplitPanel).position))}
      >
        <div slot="start" className="query-editor">
          {debug.going ? (
            <DebugSource live={debug.going} home={debug.unit} onSaid={debug.say} />
          ) : held === "" && !draft ? (
            <div className="pane-state">
              <EmptyState icon={faFileCode} title="No source to show">
                {unreadable || "The package has no body."}
              </EmptyState>
            </div>
          ) : (
            <SqlEditor
              key={`${part} ${locked !== ""}`}
              ref={editor}
              dialect={traits?.editorDialect ?? ""}
              formatDialect={traits?.formatDialect ?? ""}
              value={text}
              onChange={type}
              onRun={execute}
              onFormat={format}
              onSave={() => saveNow(draft)}
              schema={completion.schema}
              otherSchemas={completion.otherSchemas}
              errorMark={failedHere?.mark ?? null}
              readOnly={locked !== ""}
              autoFocus={matchMedia("(pointer: fine)").matches}
              gutter={debug.gutter}
              onBreakpoint={debug.onBreakpoint}
              onBreakpointLines={debug.onBreakpointLines}
            />
          )}
        </div>
        <div slot="end" className="query-results">
          <section
            className="results"
            aria-label="Run"
            data-busy={waiting && !debugging}
            aria-busy={running && !debugging}
          >
            <div className="results-strip">
              <Tabs
                label="Run"
                base={base}
                className="results-tabs"
                active={shown}
                onChange={(name) => setPicked({ run: run?.queryId, name })}
                tabs={tabs}
              />
            </div>
            <TabPanel
              base={base}
              name="arguments"
              active={shown === "arguments"}
              className="results-panel routine-panel"
            >
              {isPackage && (
                <wa-select
                  className="routine-pick"
                  size="s"
                  label="Routine to run"
                  placeholder="Pick a routine"
                  value={targetId}
                  onInput={(e) =>
                    void navigate(
                      routineHref(
                        connection.id,
                        tab.schema,
                        tab.routineId,
                        String((e.target as WaSelect).value),
                      ),
                      { replace: true },
                    )
                  }
                >
                  {routine.routines.map((r) => (
                    <wa-option key={r.id} value={r.id}>
                      {signatureOf(r)}
                    </wa-option>
                  ))}
                </wa-select>
              )}
              {target && (
                <ArgumentForm
                  key={targetId}
                  routine={target}
                  fills={fills}
                  checked={checked}
                  base={`${base}f`}
                  may={<May why={runWhy} />}
                  call={sql}
                  notice={
                    unsaved && (
                      <wa-callout variant="neutral" size="s">
                        Run calls the routine as the database holds it, not your unsaved edits.
                      </wa-callout>
                    )
                  }
                  onFill={(index, fill) =>
                    setFilled({
                      id: targetId,
                      fills: fills.map((f, i) => (i === index ? fill : f)),
                      checked,
                    })
                  }
                  onRun={execute}
                />
              )}
            </TabPanel>
            {debug.supported && (
              <TabPanel
                base={base}
                name="debugger"
                active={shown === "debugger"}
                className="results-panel routine-panel debug-panel"
              >
                {debug.going ? (
                  <DebugRun live={debug.going} />
                ) : (
                  <Preflight
                    check={debug.check}
                    name={target?.name ?? routine.name}
                    why={debug.why}
                    limit={debug.limit}
                    busy={debug.starting}
                    onLimit={debug.setLimit}
                    onStart={debug.start}
                    onPrepare={debug.prepare}
                    onPutBack={debug.putBack}
                    onOpenSql={debug.openSql}
                    onOpenUnit={debug.openPoint}
                  />
                )}
              </TabPanel>
            )}
            <TabPanel
              base={base}
              name="output"
              active={shown === "output"}
              className="results-panel"
            >
              <DebugOutput
                live={debug.live}
                run={run}
                name={target?.name ?? routine.name}
                onRetry={execute}
              />
            </TabPanel>
            {results.map((r) => (
              <TabPanel
                key={r.result}
                base={base}
                name={`r${r.result}`}
                active={shown === `r${r.result}`}
                className="results-panel"
              >
                <StatementView view={viewOf(statement!, r)} run={run!} />
              </TabPanel>
            ))}
            <TabPanel
              base={base}
              name="messages"
              active={shown === "messages"}
              className="results-panel"
            >
              <RunMessages messages={messages} />
            </TabPanel>
          </section>
        </div>
      </wa-split-panel>
      <ConfirmDialog
        open={asking !== null}
        title={`Discard your edits to ${routine.name}?`}
        confirmLabel="Discard edits"
        onConfirm={() => {
          discard();
          if (asking === "read") {
            onRead();
          }
          setAsking(null);
        }}
        onCancel={() => setAsking(null)}
      >
        <p className="routine-alert-line">The routine in the database is not changed.</p>
      </ConfirmDialog>
    </div>
  );
}

/** viewOf is a result set of the call as a query tab draws one of several. */
function viewOf(statement: StatementRun, result: ResultRun): ResultView {
  const done = result.done || statement.status !== "running";
  return {
    statement,
    result,
    key: `r${result.result}`,
    number: `${result.result + 1}`,
    several: true,
    status: done ? "done" : "running",
    rowCount: result.done ? result.rowCount : BigInt(result.kept),
    capped: result.capped,
  };
}

/** May says what a run may do to the database, in words, before it is asked for. */
function May({ why }: { why: string }) {
  const { connection } = useWorkspace();
  if (why !== "") {
    return why;
  }
  if (connection.readOnly) {
    return (
      <>
        <span className="chip chip-warning">read-only</span> A routine that writes is refused.
      </>
    );
  }
  if (connection.confirmWrites) {
    return (
      <>
        <span className="chip">confirm writes</span> You are asked before it runs.
      </>
    );
  }
  return `It may write to ${connection.database || engineName(connection.engine)}, and what it writes is committed.`;
}

/** CompileErrors is why the routine, as the database keeps it, does not compile. */
function CompileErrors({
  errors,
  invalid,
  onReveal,
}: {
  errors: CompileError[];
  invalid: boolean;
  /** onReveal shows an error's place, or is null while the editor holds other text than the database's. */
  onReveal: ((e: CompileError) => void) | null;
}) {
  return (
    <div className="pane-alert">
      <wa-callout variant="warning">
        <span slot="icon">
          <FontAwesomeIcon icon={faTriangleExclamation} />
        </span>
        <p className="routine-alert-line">
          {invalid
            ? "It does not compile. The database keeps it and will not run it."
            : "It compiles, with warnings."}
        </p>
        <ol className="routine-errors" aria-label="Compile errors">
          {errors.map((e, i) => {
            const at = `${e.part === RoutinePart.BODY ? "Body, line" : "Line"} ${e.line}, column ${e.column}`;
            return (
              <li key={i}>
                {onReveal ? (
                  <wa-button size="s" appearance="plain" onClick={() => onReveal(e)}>
                    {at}
                  </wa-button>
                ) : (
                  <span className="text-quiet">{at}</span>
                )}{" "}
                <span className="mono">{e.message}</span>
              </li>
            );
          })}
        </ol>
      </wa-callout>
    </div>
  );
}
