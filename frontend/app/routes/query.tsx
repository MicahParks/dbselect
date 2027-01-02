import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/split-panel/split-panel.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaSplitPanel from "@awesome.me/webawesome-pro/dist/components/split-panel/split-panel.js";
import { faBolt } from "@fortawesome/sharp-solid-svg-icons/faBolt";
import { faClockRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faClockRotateLeft";
import { faDiagramSubtask } from "@fortawesome/sharp-solid-svg-icons/faDiagramSubtask";
import { faFileExport } from "@fortawesome/sharp-solid-svg-icons/faFileExport";
import { faColon } from "@fortawesome/sharp-solid-svg-icons/faColon";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faFloppyDisks } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisks";
import { faForward } from "@fortawesome/sharp-solid-svg-icons/faForward";
import { faHashtag } from "@fortawesome/sharp-solid-svg-icons/faHashtag";
import { faIndent } from "@fortawesome/sharp-solid-svg-icons/faIndent";
import { faKeyboard } from "@fortawesome/sharp-solid-svg-icons/faKeyboard";
import { faLayerGroup } from "@fortawesome/sharp-solid-svg-icons/faLayerGroup";
import { faMagnifyingGlassChart } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassChart";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faStop } from "@fortawesome/sharp-solid-svg-icons/faStop";
import { faTableColumns } from "@fortawesome/sharp-solid-svg-icons/faTableColumns";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { Navigate, useNavigate } from "react-router";

import { AcrossHint } from "~/across/hint";
import { useAcross } from "~/across/use-across";
import { ErrorCallout } from "~/components/error-callout";
import { type Command, useCommands } from "~/components/palette";
import { openShortcuts } from "~/components/shortcuts";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { canFormat } from "~/editor/format";
import type { HelperStatus } from "~/editor/helpers";
import { SqlEditor, type RunTarget, type SqlEditorHandle } from "~/editor/sql-editor";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { ExplainMode, Misplacement } from "~/gen/dbselect/v1/dbselect_service_pb";
import { FileState } from "~/gen/dbselect/v1/folder_pb";
import { unheard } from "~/lib/api";
import { can, engineName, speaksSql } from "~/lib/engine";
import { own } from "~/lib/events";
import { useLasting } from "~/lib/lasting";
import { useMedia } from "~/lib/media";
import { usePersistedNumber } from "~/lib/persist";
import { identity } from "~/lib/session";
import { countOf } from "~/lib/text";
import { shownAt } from "~/pipeline/model";
import { PipelineView } from "~/pipeline/pipeline-view";
import { plans } from "~/report/model";
import { reportStore } from "~/report/store";
import { SnippetDrawer } from "~/settings/snippet-drawer";
import { openExport } from "~/tools/open";
import { useAskWrite } from "~/workspace/confirm-writes";
import { isOpen, useTransaction } from "~/workspace/consoles";
import { useUnit, useWorkspace } from "~/workspace/context";
import { DumpSqlChip } from "~/dump/query-words";
import { EditorHints } from "~/workspace/editor-hints";
import { markFor, placeOf } from "~/workspace/error-place";
import { pushHistory } from "~/workspace/history";
import { HistoryDrawer } from "~/workspace/history-drawer";
import { ParamStrip, type ParamStripHandle } from "~/workspace/param-strip";
import {
  answered,
  setParameter,
  stillAsked,
  useAsked,
  useParameters,
  type Needs,
} from "~/workspace/parameters";
import { useQueryCompletion } from "~/workspace/query-completion";
import { useQueryHelpers } from "~/workspace/query-helpers";
import { ResultsPane } from "~/workspace/results";
import { firstMark, OverwriteDialog, QueryFileNotice } from "~/workspace/query-file";
import { askOf, endsOf } from "~/workspace/run-ask";
import { QueryStatus, type Settled } from "~/workspace/query-status";
import { ranSql, runs, useRun, type RunOptions, type StatementRun } from "~/workspace/runs";
import { SaveQueryDialog, useSaveQuery } from "~/workspace/save-query";
import { tabHref, useTabs, type QueryTab as QueryTabModel } from "~/workspace/store";
import { tabPlace } from "~/workspace/tab-place";
import { numbered } from "~/workspace/views";
import { TransactionControls, type Refusal } from "~/workspace/transaction";
import { ONE_STATEMENT, useMany } from "~/workspace/use-many";
import type { Route } from "./+types/query";

const BESIDE = "(height < 30rem) and (width >= 40rem)";
const ONE_PLAN = "A plan is one database's";

export default function QueryTab({ params }: Route.ComponentProps) {
  const { connection, store } = useWorkspace();
  const tabs = useTabs(store);
  const tab = tabs.find((t) => t.id === params.tabId);
  if (!tab || tab.kind !== "query") {
    return <Navigate to={`/c/${connection.id}`} replace />;
  }
  return <QueryView key={tab.id} tab={tab} />;
}

function QueryView({ tab }: { tab: QueryTabModel }) {
  const { connection, traits, store } = useWorkspace();
  const navigate = useNavigate();
  const uid = useId();
  const isSql = speaksSql(connection.engine);
  const unit = useUnit();
  const formatReason = canFormat(traits?.formatDialect ?? "")
    ? ""
    : `${engineName(connection.engine)}: there is no formatter for this database's ${isSql ? "SQL" : "commands"}.`;
  const explains = can(connection, Capability.EXPLAIN);
  const analyzes = explains && (traits?.explainAnalyze ?? false);
  const suggests = can(connection, Capability.INDEX_REPORT) && plans(connection.engine);
  const editor = useRef<SqlEditorHandle>(null);
  const pipelines = traits?.editorDialect === "MongoDB";
  const stages = pipelines && (tab.stages ?? false);
  // The editor stays drawn under the stages, unseen: it holds the text they are parts of, and its history.
  const backToText = (at?: number) => {
    store.updateQuery(tab.id, { stages: false });
    window.setTimeout(() => {
      if (at === undefined) {
        editor.current?.focus();
      } else {
        editor.current?.reveal(at);
      }
    });
  };
  const showStages = () => {
    shownAt.delete(tab.id);
    editor.current?.setCursor(editor.current.cursor());
    store.updateQuery(tab.id, { stages: true });
  };
  const [needs, setNeeds] = useState<Needs | null>(null);
  const many = useMany(tab, setNeeds, (target) => start(target, ExplainMode.UNSPECIFIED, given));
  const across = useAcross(tab, editor);
  const here = tabPlace(connection.id, tab.id);
  const alone = useRun(here);
  const run = many.running || many.settled ? undefined : alone;
  const running = many.running || run?.status === "running";
  const waiting = useLasting(running);
  const ended = many.settled ?? run;
  const [found] = useState(running ? undefined : ended?.queryId);
  const [settled, setSettled] = useState<Settled>();
  if (ended && !running && settled !== ended) {
    setSettled(ended);
  }
  const [cancelling, setCancelling] = useState(false);
  useEffect(() => {
    if (!running) {
      setCancelling(false);
    }
  }, [running]);
  const completion = useQueryCompletion();
  const helpers = useQueryHelpers();
  const [hints, setHints] = useState<HelperStatus>();
  const [keeping, setKeeping] = useState<string>();
  const [historyOpen, setHistoryOpen] = useState(false);
  const beside = useMedia(BESIDE);
  const [split, setSplit] = usePersistedNumber("dbselect.querySplit", 40);
  const [splitBeside, setSplitBeside] = usePersistedNumber("dbselect.querySplitBeside", 45);
  const [splitStages, setSplitStages] = usePersistedNumber("dbselect.querySplitStages", 65);
  const inTransaction = isOpen(useTransaction(connection.id, tab.id));
  const [refused, setRefused] = useState<Refusal | null>(null);
  const errorMark = useMemo(() => markFor(run), [run]);
  const place = useMemo(
    () =>
      placeOf(run, errorMark, tab.sql, (at) =>
        stages ? backToText(at) : editor.current?.reveal(at),
      ),
    [run, errorMark, tab.sql, stages],
  );
  const empty = tab.sql.trim() === "";
  const {
    linked,
    changed: changedOnDisk,
    asking: replacing,
    setAsking: setReplacing,
    overwrite,
    savable,
    why: saveReason,
    overwriting,
    save,
    saveAs,
    naming,
    setNaming,
  } = useSaveQuery(tab);

  // The file's text can replace the tab's while it is shown: the editor owns its own after it is drawn.
  const inEditor = useRef(tab.sql);
  useEffect(() => {
    if (tab.sql !== inEditor.current) {
      inEditor.current = tab.sql;
      editor.current?.setValue(tab.sql);
    }
  }, [tab.sql]);
  const conflicted = linked?.file?.state === FileState.CONFLICT && firstMark(tab.sql) >= 0;
  const unrunnable = empty || conflicted;

  const binds = isSql && can(connection, Capability.QUERY_PARAMETERS);
  const asking = binds && !tab.asWritten;
  const asked = useAsked(connection.id, tab.sql, asking);
  const values = useParameters(here);
  const strip = useRef<ParamStripHandle>(null);
  const given: RunOptions = { parameters: values, asWritten: binds && !asking };
  // A run may come before the fields have caught up with the text: the ones it was refused for are shown at once.
  const unseen = [...(needs?.missing ?? []), ...(needs?.unreadable ?? [])].filter(
    (name) => !asked.some((a) => a.name === name),
  );
  useEffect(() => setNeeds((now) => stillAsked(now, asked)), [asked]);
  const parameters = asking
    ? [...asked, ...unseen.map((name) => ({ name, misplacement: Misplacement.UNSPECIFIED }))]
    : [];
  const last = useRef({ all: false, explain: ExplainMode.UNSPECIFIED });

  const askWrite = useAskWrite();
  const start = (target: RunTarget, explain: ExplainMode, options: RunOptions = {}) => {
    setRefused(null);
    setNeeds(null);
    many.forget();
    across.forget();
    void runs.start(tab.id, connection.id, target, explain, options).then((done) => {
      if (across.refused(done, (more) => start(target, explain, { ...options, ...more }))) {
        return;
      }
      if (done.needs) {
        const { missing, unreadable } = done.needs;
        setNeeds({ missing, unreadable, round: done.startedAt });
        return;
      }
      if (done.asks) {
        const count = done.asks.statements.length;
        const words = {
          unit,
          title: `Run ${countOf(count, `${unit} that may write`, `${unit}s that may write`)}`,
          confirmLabel: count === 1 ? "Run it" : "Run them",
          lead:
            count === 1
              ? `This ${unit} may write, and nothing has run yet:`
              : `These ${unit}s may write, and nothing has run yet:`,
          ends: endsOf({ engine: connection.engine, target, explain, inTransaction }),
          values: done.parameters,
        };
        askWrite(
          askOf(done.asks, words, () =>
            start(target, explain, { ...options, writesConfirmed: true }),
          ),
        );
        return;
      }
      pushHistory(identity(connection), {
        sql: ranSql(done),
        at: Date.now(),
        ok: done.status === "done",
        durationMs: Number(done.durationMs ?? 0),
      });
    });
  };
  const execute = (all: boolean, explain = ExplainMode.UNSPECIFIED, fromStrip = false) => {
    if (running || conflicted || !editor.current) {
      return;
    }
    const target = editor.current.runTarget(all);
    if (target.text.trim() === "") {
      return;
    }
    last.current = { all, explain };
    if (many.on) {
      if (all || explain !== ExplainMode.UNSPECIFIED) {
        notify(all ? `${ONE_STATEMENT}.` : `${ONE_PLAN}.`, "warning", 6000);
        return;
      }
      setNeeds(null);
      many.start(target, { parameters: values, asWritten: binds && !asking });
    } else {
      start(target, explain, given);
    }
    if (!fromStrip && !stages && matchMedia("(pointer: fine)").matches) {
      editor.current.focus();
    }
  };
  const runTo = (statement: { text: string; offset: number }, explain: boolean) => {
    if (!running && !conflicted) {
      start(statement, explain ? ExplainMode.PLAN : ExplainMode.UNSPECIFIED);
    }
  };
  const again = () => {
    if (run && !running) {
      start({ text: run.sql, offset: run.offset, cursor: run.cursor }, run.explain, {
        countAll: run.countAll,
        parameters: run.parameters,
        asWritten: run.asWritten,
      });
    }
  };
  // The statement runs again by a cursor at its start, alone and to its end, whatever ran with it.
  const countAll = (statement: StatementRun) => {
    if (run && !running) {
      start({ text: run.sql, offset: run.offset, cursor: statement.offset }, run.explain, {
        countAll: true,
        parameters: run.parameters,
        asWritten: run.asWritten,
      });
    }
  };
  const cancel = () => {
    setCancelling(true);
    if (many.running) {
      many.cancel();
    } else {
      void runs.cancel(tab.id, connection.id);
    }
  };

  const exportAll = () => {
    const target = editor.current?.runTarget(false);
    if (target && target.text.trim() !== "") {
      openExport({ sql: target.text, cursor: target.cursor, ...given });
    }
  };

  const turn = () => {
    setNeeds(null);
    store.updateQuery(tab.id, { asWritten: asking });
  };

  const format = () => {
    if (!isSql) {
      return;
    }
    try {
      editor.current?.format();
      editor.current?.focus();
    } catch (err) {
      notify(`Not formatted. ${err instanceof Error ? err.message : String(err)}`, "warning", 6000);
    }
  };

  // The report plans it and shows what it lacks, and keeps the text to plan again.
  const suggestIndexes = () => {
    const statement = editor.current?.statement() ?? "";
    const report = reportStore(connection.id);
    report.set({ statement, asked: tab.id });
    report.plan({ statement });
    void navigate(tabHref(connection.id, store.openIndexReport()));
  };

  const expandStar = () => {
    const left = editor.current?.expandStar();
    if (left) {
      const whose = left.unknown ? `of ${left.unknown} ` : "";
      notify(`The columns ${whose}are not known here, so * was left as it is.`, "warning", 6000);
    }
    editor.current?.focus();
  };

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (!(event.ctrlKey || event.metaKey) || event.altKey) {
      return;
    }
    if ((event.target as Element).closest(".cm-content, wa-drawer, wa-dialog")) {
      return;
    }
    if (event.key === "Enter") {
      event.preventDefault();
      const fromStrip = (event.target as Element).closest(".query-params") !== null;
      execute(event.shiftKey, ExplainMode.UNSPECIFIED, fromStrip);
    } else if (event.key.toLowerCase() === "s" && !event.shiftKey) {
      event.preventDefault();
      save();
    }
  };

  useCommands((): Command[] => {
    const group = "This query";
    return [
      ...(running
        ? [
            {
              id: "query:cancel",
              group,
              label: "Cancel",
              detail: `the running ${unit}`,
              icon: faStop,
              keywords: "stop abort kill",
              run: cancel,
            },
          ]
        : [
            {
              id: "query:run",
              group,
              label: "Run",
              detail: "Ctrl Enter",
              icon: faPlay,
              keywords: `execute selection ${unit} cursor`,
              run: () => execute(false),
            },
            ...(many.on
              ? []
              : [
                  {
                    id: "query:run-all",
                    group,
                    label: "Run all",
                    detail: "Ctrl Shift Enter",
                    icon: faForward,
                    keywords: `execute every ${unit} script`,
                    run: () => execute(true),
                  },
                ]),
            ...(explains && !many.on
              ? [
                  {
                    id: "query:explain",
                    group,
                    label: "Explain",
                    detail: "the plan, without running",
                    icon: faDiagramSubtask,
                    keywords: "plan tree cost",
                    run: () => execute(false, ExplainMode.PLAN),
                  },
                  ...(analyzes
                    ? [
                        {
                          id: "query:explain-analyze",
                          group,
                          label: "Explain analyze",
                          detail: "runs, then rolls back",
                          icon: faDiagramSubtask,
                          keywords: "plan tree time rows actual",
                          run: () => execute(false, ExplainMode.ANALYZE),
                        },
                      ]
                    : []),
                ]
              : []),
            ...(suggests && !empty
              ? [
                  {
                    id: "query:suggest-indexes",
                    group,
                    label: "Suggest indexes",
                    detail: "from the plan, without running",
                    icon: faMagnifyingGlassChart,
                    keywords: "missing index slow explain plan report",
                    run: suggestIndexes,
                  },
                ]
              : []),
            ...(run && !run.countAll ? run.statements : [])
              .filter((s) => s.results.some((r) => r.capped))
              .map((s) => ({
                id: `query:count-all:${s.index}`,
                group,
                label: "Count all",
                detail: `runs ${numbered(unit, s.index).toLowerCase()} again, to its last row`,
                icon: faHashtag,
                keywords: "rows total more read every",
                run: () => countAll(s),
              })),
          ]),
      ...many.commands,
      ...(isSql && formatReason === ""
        ? [
            {
              id: "query:format",
              group,
              label: "Format",
              detail: "Shift Alt F",
              icon: faIndent,
              keywords: "lay out indent pretty beautify",
              run: format,
            },
          ]
        : []),
      ...(pipelines
        ? [
            {
              id: "query:stages",
              group,
              label: stages ? "Show the pipeline as text" : "Show the pipeline as stages",
              icon: faLayerGroup,
              keywords: "aggregate aggregation builder stage preview",
              run: () => (stages ? backToText() : showStages()),
            },
          ]
        : []),
      ...(savable
        ? [
            {
              id: "query:save",
              group,
              label: "Save",
              detail: "Ctrl S",
              icon: faFloppyDisk,
              keywords: "keep saved query",
              run: save,
            },
          ]
        : []),
      ...(linked && !empty
        ? [
            {
              id: "query:save-as",
              group,
              label: "Save as…",
              detail: "another saved query",
              icon: faFloppyDisks,
              keywords: "copy duplicate saved query",
              run: saveAs,
            },
          ]
        : []),
      ...(empty || many.on
        ? []
        : [
            {
              id: "query:export-all",
              group,
              label: "Export all rows to file…",
              detail: `the ${unit} at the cursor, run again`,
              icon: faFileExport,
              keywords: "csv json sql insert download save whole result every row dump",
              run: exportAll,
            },
          ]),
      ...(parameters.length > 0
        ? [
            {
              id: "query:parameters",
              group,
              label: "Go to parameters",
              detail: "the values this query asks for",
              icon: faColon,
              keywords: "variable bind placeholder value",
              run: () => strip.current?.focus(),
            },
          ]
        : []),
      ...(binds
        ? [
            {
              id: "query:ask-parameters",
              group,
              label: `Ask for :name values: turn ${asking ? "off" : "on"}`,
              detail: asking ? "sends the text as written" : "binds each as a parameter",
              icon: faColon,
              keywords: "variable bind placeholder parameters",
              run: turn,
            },
          ]
        : []),
      {
        id: "query:history",
        group,
        label: "History",
        detail: "what ran on this database",
        icon: faClockRotateLeft,
        keywords: "earlier previous statements",
        run: () => setHistoryOpen(true),
      },
      ...(hints?.star
        ? [
            {
              id: "query:expand-star",
              group: "Editor",
              label: "Expand * to columns",
              detail: "at the cursor",
              icon: faTableColumns,
              keywords: "star select all names",
              run: expandStar,
            },
          ]
        : []),
      ...(helpers?.snippets ?? []).map((snippet) => ({
        id: `query:snippet:${snippet.letters}`,
        group: "Snippets",
        label: snippet.name,
        detail: snippet.letters,
        icon: faBolt,
        keywords: "snippet insert write",
        run: () => {
          editor.current?.focus();
          editor.current?.insertSnippet(snippet);
        },
      })),
      ...(isSql
        ? [
            {
              id: "query:snippets",
              group: "Snippets",
              label: "Edit snippets",
              detail: "in Settings",
              icon: faBolt,
              keywords: "snippet settings new",
              run: () => void navigate("/settings/snippets"),
            },
          ]
        : []),
    ];
  });

  const items: ToolbarItem[] = [
    {
      id: "run",
      slot: (
        <>
          <wa-button
            id={`${uid}run`}
            className="cta"
            variant="brand"
            size="s"
            disabled={unrunnable}
            loading={waiting}
            onClick={() => execute(false)}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faPlay} />
            </span>
            Run
          </wa-button>
          <wa-tooltip for={`${uid}run`}>
            {conflicted
              ? "Resolve the conflict marks first"
              : empty
                ? `Type a ${unit} to run`
                : many.on
                  ? `The ${unit} at the cursor, on ${countOf(many.on.length, "database")}. Only one that reads. (Ctrl+Enter)`
                  : `The selection, or the ${unit} at the cursor (Ctrl+Enter)`}
          </wa-tooltip>
        </>
      ),
    },
    ...many.chip,
    {
      id: "run-all",
      label: "Run all",
      icon: faForward,
      keep: 5,
      disabled: waiting || unrunnable || many.on !== undefined,
      why: conflicted
        ? "resolve the conflict marks first"
        : many.on
          ? ONE_STATEMENT
          : `every ${unit}`,
      hint: "Ctrl+Shift+Enter",
      onSelect: () => execute(true),
    },
    ...(explains
      ? [
          {
            id: "explain",
            label: "Explain",
            icon: faDiagramSubtask,
            keep: 4,
            disabled: waiting || unrunnable || many.on !== undefined,
            ...(analyzes && !many.on
              ? {
                  choices: [
                    {
                      id: "plan",
                      label: "Explain",
                      onSelect: () => execute(false, ExplainMode.PLAN),
                    },
                    {
                      id: "analyze",
                      label: "Explain analyze",
                      hint: "runs, then rolls back",
                      onSelect: () => execute(false, ExplainMode.ANALYZE),
                    },
                  ],
                }
              : {
                  why: many.on ? ONE_PLAN : "the plan, without running",
                  onSelect: () => execute(false, ExplainMode.PLAN),
                }),
          },
        ]
      : []),
    ...(isSql
      ? [
          {
            id: "format",
            label: "Format",
            icon: faIndent,
            keep: 2,
            disabled: formatReason !== "",
            why: formatReason || "the selection, or everything",
            hint: formatReason ? undefined : "Shift+Alt+F",
            onSelect: format,
          },
        ]
      : []),
    ...(pipelines
      ? [
          {
            id: "stages",
            label: "Stages",
            icon: faLayerGroup,
            keep: 4,
            appearance: stages ? ("outlined" as const) : undefined,
            why: stages
              ? "Back to the text"
              : "The aggregate at the cursor as a list of stages, each with the documents it gives",
            onSelect: () => (stages ? backToText() : showStages()),
          },
        ]
      : []),
    {
      id: "history",
      label: "History",
      icon: faClockRotateLeft,
      keep: 1,
      why: "what ran here",
      onSelect: () => setHistoryOpen(true),
    },
    {
      id: "save",
      label: "Save",
      icon: faFloppyDisk,
      keep: 3,
      disabled: !savable,
      loading: overwriting,
      why: saveReason,
      hint: savable ? "Ctrl+S" : undefined,
      onSelect: save,
    },
    ...(linked
      ? [
          {
            id: "save-as",
            label: "Save as…",
            icon: faFloppyDisks,
            place: "more" as const,
            disabled: empty,
            why: "as another saved query",
            onSelect: saveAs,
          },
        ]
      : []),
    ...(isSql
      ? [
          {
            id: "save-snippet",
            label: "Save selection as snippet…",
            icon: faBolt,
            place: "more" as const,
            disabled: !hints?.selected,
            why: hints?.selected ? "to write again by a few letters" : "Select the text to keep",
            onSelect: () => setKeeping(editor.current?.selection()),
          },
        ]
      : []),
    ...(binds
      ? [
          {
            id: "parameters",
            label: "Ask for :name values",
            icon: faColon,
            place: "more" as const,
            checked: asking,
            why: "off sends the text as written",
            onSelect: turn,
          },
        ]
      : []),
    ...(suggests
      ? [
          {
            id: "suggest-indexes",
            label: "Suggest indexes",
            icon: faMagnifyingGlassChart,
            place: "more" as const,
            disabled: empty,
            why: "from the statement’s plan, without running it",
            onSelect: suggestIndexes,
          },
        ]
      : []),
    ...many.tool,
    ...(isSql ? across.tool : []),
    {
      id: "shortcuts",
      label: "Keyboard shortcuts",
      icon: faKeyboard,
      place: "more" as const,
      onSelect: openShortcuts,
    },
    ...(inTransaction
      ? [
          {
            id: "transaction",
            slot: <TransactionControls tabId={tab.id} disabled={running} onRefused={setRefused} />,
          },
        ]
      : []),
  ];

  const notice = refused ? (
    <ErrorCallout
      title={
        !refused.commit
          ? "The transaction was not rolled back"
          : unheard(refused.error)
            ? "Whether the transaction was committed is not known"
            : "The transaction was not committed"
      }
      error={refused.error}
    >
      <wa-button size="s" appearance="plain" onClick={() => setRefused(null)}>
        Dismiss
      </wa-button>
    </ErrorCallout>
  ) : (
    many.refusal || across.notice
  );

  return (
    <div className="tab-pane query-pane" onKeyDown={onKeyDown}>
      <Toolbar
        label="Query"
        className="query-toolbar"
        items={items}
        end={
          <>
            <DumpSqlChip />
            <EditorHints
              status={hints}
              onNext={() => editor.current?.nextPlace()}
              onDone={() => editor.current?.endPlaces()}
            />
            <QueryStatus
              waiting={waiting}
              going={many.going || across.going(run) || undefined}
              cancelling={cancelling}
              onCancel={cancel}
              settled={settled}
              fresh={settled?.queryId !== found}
            />
          </>
        }
      />
      <QueryFileNotice
        tab={tab}
        linked={linked}
        changed={changedOnDisk}
        onKeep={() => store.updateQuery(tab.id, { base: linked?.sql })}
        onTake={() => store.updateQuery(tab.id, { base: linked?.sql, sql: linked?.sql ?? "" })}
        onOpen={() => void navigate(tabHref(connection.id, store.newQueryTab(linked?.sql ?? "")))}
        onReveal={(at) => editor.current?.reveal(at)}
        onDismissLost={() => store.updateQuery(tab.id, { lost: undefined })}
      />
      <wa-split-panel
        className="query-split"
        orientation={beside ? "horizontal" : "vertical"}
        position={beside ? splitBeside : stages ? splitStages : split}
        onwa-reposition={own((e) =>
          (beside ? setSplitBeside : stages ? setSplitStages : setSplit)(
            (e.currentTarget as WaSplitPanel).position,
          ),
        )}
      >
        <div slot="start" className="query-editor" data-stages={stages} {...across.watch}>
          {stages && (
            <PipelineView
              tab={tab}
              editor={editor}
              catalog={completion.catalog}
              explains={explains}
              inTransaction={inTransaction}
              onRun={execute}
              onRunTo={runTo}
              onSave={save}
              onLeave={backToText}
            />
          )}
          <SqlEditor
            ref={editor}
            dialect={traits?.editorDialect ?? ""}
            formatDialect={traits?.formatDialect ?? ""}
            value={tab.sql}
            onChange={(sql) => {
              inEditor.current = sql;
              store.updateQuery(tab.id, { sql });
            }}
            onRun={execute}
            onFormat={format}
            onSave={save}
            schema={completion.schema}
            otherSchemas={completion.otherSchemas}
            commands={completion.commands}
            catalog={completion.catalog}
            keyspace={completion.keyspace}
            helpers={helpers}
            onHelperStatus={setHints}
            errorMark={place ? errorMark : null}
            autoFocus={!stages}
          />
          {across.panel}
          {!across.on && isSql && <AcrossHint sql={tab.sql} catalog={completion.catalog} />}
          {parameters.length > 0 && (
            <ParamStrip
              ref={strip}
              engine={connection.engine}
              asked={parameters}
              values={values}
              needs={needs}
              onChange={(name, change) => {
                setNeeds((now) => answered(now, name));
                setParameter(here, name, change);
              }}
              onRun={() => execute(last.current.all, last.current.explain, true)}
              onLeave={() => editor.current?.focus()}
            />
          )}
        </div>
        <div slot="end" className="query-results">
          {many.results(waiting, notice) || (
            <ResultsPane
              run={run}
              waiting={waiting}
              place={place}
              onRetry={again}
              onCountAll={countAll}
              notice={notice}
              empty={across.empty}
            />
          )}
        </div>
      </wa-split-panel>
      <HistoryDrawer
        identity={identity(connection)}
        open={historyOpen}
        onClose={() => setHistoryOpen(false)}
        onPick={(sql) => {
          editor.current?.setValue(sql);
          store.updateQuery(tab.id, { sql });
          setHistoryOpen(false);
          editor.current?.focus();
        }}
        onOpen={(sql) => {
          setHistoryOpen(false);
          void navigate(tabHref(connection.id, store.newQueryTab(sql)));
        }}
      />
      {many.picker}
      {across.dialog}
      <OverwriteDialog
        path={linked?.file?.path ?? ""}
        open={replacing}
        busy={overwriting}
        onConfirm={overwrite}
        onCancel={() => setReplacing(false)}
      />
      {isSql && (
        <SnippetDrawer
          open={keeping !== undefined}
          sql={keeping}
          onClose={() => {
            setKeeping(undefined);
            // Once shut the drawer gives the focus to the button that opened it, a task later.
            window.setTimeout(() => editor.current?.focus());
          }}
        />
      )}
      {naming !== null && (
        <SaveQueryDialog
          sql={tab.sql}
          name={naming}
          onClose={() => setNaming(null)}
          onSaved={(q) => {
            store.updateQuery(tab.id, {
              savedId: q.id,
              title: q.name,
              base: q.file ? q.sql : undefined,
              lost: undefined,
            });
            setNaming(null);
          }}
        />
      )}
    </div>
  );
}
