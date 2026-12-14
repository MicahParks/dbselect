import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/split-panel/split-panel.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaSplitPanel from "@awesome.me/webawesome-pro/dist/components/split-panel/split-panel.js";
import { faClockRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faClockRotateLeft";
import { faDiagramSubtask } from "@fortawesome/sharp-solid-svg-icons/faDiagramSubtask";
import { faFileExport } from "@fortawesome/sharp-solid-svg-icons/faFileExport";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faFloppyDisks } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisks";
import { faForward } from "@fortawesome/sharp-solid-svg-icons/faForward";
import { faHashtag } from "@fortawesome/sharp-solid-svg-icons/faHashtag";
import { faIndent } from "@fortawesome/sharp-solid-svg-icons/faIndent";
import { faKeyboard } from "@fortawesome/sharp-solid-svg-icons/faKeyboard";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faStop } from "@fortawesome/sharp-solid-svg-icons/faStop";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { Navigate, useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { type Command, useCommands } from "~/components/palette";
import { openShortcuts } from "~/components/shortcuts";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { canFormat } from "~/editor/format";
import { SqlEditor, type RunTarget, type SqlEditorHandle } from "~/editor/sql-editor";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { ExplainMode } from "~/gen/dbselect/v1/dbselect_service_pb";
import { can, engineName, speaksSql } from "~/lib/engine";
import { own } from "~/lib/events";
import { useMedia } from "~/lib/media";
import { usePersistedNumber } from "~/lib/persist";
import { identity } from "~/lib/session";
import { countOf } from "~/lib/text";
import { openExport } from "~/tools/open";
import { useAskWrite } from "~/workspace/confirm-writes";
import { isOpen, useTransaction } from "~/workspace/consoles";
import { useUnit, useWorkspace } from "~/workspace/context";
import { markFor, placeOf } from "~/workspace/error-place";
import { pushHistory } from "~/workspace/history";
import { HistoryDrawer } from "~/workspace/history-drawer";
import { useQueryCompletion } from "~/workspace/query-completion";
import { ResultsPane } from "~/workspace/results";
import { QueryStatus } from "~/workspace/query-status";
import {
  ranSql,
  runs,
  useRun,
  type QueryRun,
  type RunOptions,
  type StatementRun,
} from "~/workspace/runs";
import { SaveQueryDialog, useSaveQuery } from "~/workspace/save-query";
import { tabHref, useTabs, type QueryTab as QueryTabModel } from "~/workspace/store";
import { numbered } from "~/workspace/views";
import { TransactionControls, type Refusal } from "~/workspace/transaction";
import type { Route } from "./+types/query";

const BESIDE = "(height < 30rem) and (width >= 40rem)";
const SAID_AFTER = 150;

export default function QueryTab({ params }: Route.ComponentProps) {
  const { connection, store } = useWorkspace();
  const tabs = useTabs(store);
  const tab = tabs.find((t) => t.id === params.tabId);
  if (!tab || tab.kind !== "query") {
    return <Navigate to={`/c/${connection.id}`} replace />;
  }
  return <QueryView key={tab.id} tab={tab} />;
}

function useLasting(on: boolean, ms: number): boolean {
  const [lasting, setLasting] = useState(false);
  useEffect(() => {
    if (!on) {
      setLasting(false);
      return;
    }
    const timer = window.setTimeout(() => setLasting(true), ms);
    return () => window.clearTimeout(timer);
  }, [on, ms]);
  return on && lasting;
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
  const editor = useRef<SqlEditorHandle>(null);
  const run = useRun(tab.id);
  const running = run?.status === "running";
  const waiting = useLasting(running, SAID_AFTER);
  const [found] = useState(running ? undefined : run?.queryId);
  const [settled, setSettled] = useState<QueryRun>();
  if (run && !running && settled !== run) {
    setSettled(run);
  }
  const [cancelling, setCancelling] = useState(false);
  useEffect(() => {
    if (!running) {
      setCancelling(false);
    }
  }, [running]);
  const completion = useQueryCompletion();
  const [historyOpen, setHistoryOpen] = useState(false);
  const beside = useMedia(BESIDE);
  const [split, setSplit] = usePersistedNumber("dbselect.querySplit", 40);
  const [splitBeside, setSplitBeside] = usePersistedNumber("dbselect.querySplitBeside", 45);
  const inTransaction = isOpen(useTransaction(connection.id, tab.id));
  const [refused, setRefused] = useState<Refusal | null>(null);
  const errorMark = useMemo(() => markFor(run), [run]);
  const place = useMemo(
    () => placeOf(run, errorMark, tab.sql, (at) => editor.current?.reveal(at)),
    [run, errorMark, tab.sql],
  );
  const empty = tab.sql.trim() === "";
  const {
    linked,
    savable,
    why: saveReason,
    overwriting,
    save,
    saveAs,
    naming,
    setNaming,
  } = useSaveQuery(tab);

  const askWrite = useAskWrite();
  const start = (target: RunTarget, explain: ExplainMode, options: RunOptions = {}) => {
    setRefused(null);
    void runs.start(tab.id, connection.id, target, explain, options).then((done) => {
      if (done.asks) {
        const one = done.asks.length === 1;
        askWrite({
          title: `Run ${countOf(done.asks.length, `${unit} that may write`, `${unit}s that may write`)}`,
          confirmLabel: one ? "Run it" : "Run them",
          lead: one
            ? `This ${unit} may write, and nothing has run yet:`
            : `These ${unit}s may write, and nothing has run yet:`,
          statements: done.asks,
          run: () => start(target, explain, { ...options, writesConfirmed: true }),
        });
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
  const execute = (all: boolean, explain = ExplainMode.UNSPECIFIED) => {
    if (running || !editor.current) {
      return;
    }
    const target = editor.current.runTarget(all);
    if (target.text.trim() === "") {
      return;
    }
    start(target, explain);
    if (matchMedia("(pointer: fine)").matches) {
      editor.current.focus();
    }
  };
  const again = () => {
    if (run && !running) {
      start({ text: run.sql, offset: run.offset, cursor: run.cursor }, run.explain, {
        countAll: run.countAll,
      });
    }
  };
  // The statement runs again by a cursor at its start, alone and to its end, whatever ran with it.
  const countAll = (statement: StatementRun) => {
    if (run && !running) {
      start({ text: run.sql, offset: run.offset, cursor: statement.offset }, run.explain, {
        countAll: true,
      });
    }
  };
  const cancel = () => {
    setCancelling(true);
    void runs.cancel(tab.id, connection.id);
  };

  const exportAll = () => {
    const target = editor.current?.runTarget(false);
    if (target && target.text.trim() !== "") {
      openExport({ sql: target.text, cursor: target.cursor });
    }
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

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (!(event.ctrlKey || event.metaKey) || event.altKey) {
      return;
    }
    if ((event.target as Element).closest(".cm-content, wa-drawer, wa-dialog")) {
      return;
    }
    if (event.key === "Enter") {
      event.preventDefault();
      execute(event.shiftKey);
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
            {
              id: "query:run-all",
              group,
              label: "Run all",
              detail: "Ctrl Shift Enter",
              icon: faForward,
              keywords: `execute every ${unit} script`,
              run: () => execute(true),
            },
            ...(explains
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
      ...(empty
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
      {
        id: "query:history",
        group,
        label: "History",
        detail: "what ran on this database",
        icon: faClockRotateLeft,
        keywords: "earlier previous statements",
        run: () => setHistoryOpen(true),
      },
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
            disabled={empty}
            loading={waiting}
            onClick={() => execute(false)}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faPlay} />
            </span>
            Run
          </wa-button>
          <wa-tooltip for={`${uid}run`}>
            {empty
              ? `Type a ${unit} to run`
              : `The selection, or the ${unit} at the cursor (Ctrl+Enter)`}
          </wa-tooltip>
        </>
      ),
    },
    {
      id: "run-all",
      label: "Run all",
      icon: faForward,
      keep: 5,
      disabled: waiting || empty,
      why: `every ${unit}`,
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
            disabled: waiting || empty,
            ...(analyzes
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
                  why: "the plan, without running",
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

  return (
    <div className="tab-pane query-pane" onKeyDown={onKeyDown}>
      <Toolbar
        label="Query"
        className="query-toolbar"
        items={items}
        end={
          <QueryStatus
            waiting={waiting}
            cancelling={cancelling}
            onCancel={cancel}
            settled={settled}
            fresh={settled?.queryId !== found}
          />
        }
      />
      <wa-split-panel
        className="query-split"
        orientation={beside ? "horizontal" : "vertical"}
        position={beside ? splitBeside : split}
        onwa-reposition={own((e) =>
          (beside ? setSplitBeside : setSplit)((e.currentTarget as WaSplitPanel).position),
        )}
      >
        <div slot="start" className="query-editor">
          <SqlEditor
            ref={editor}
            dialect={traits?.editorDialect ?? ""}
            formatDialect={traits?.formatDialect ?? ""}
            value={tab.sql}
            onChange={(sql) => store.updateQuery(tab.id, { sql })}
            onRun={execute}
            onFormat={format}
            onSave={save}
            schema={completion.schema}
            otherSchemas={completion.otherSchemas}
            catalog={completion.catalog}
            keyspace={completion.keyspace}
            errorMark={place ? errorMark : null}
            autoFocus
          />
        </div>
        <div slot="end" className="query-results">
          <ResultsPane
            run={run}
            waiting={waiting}
            place={place}
            onRetry={again}
            onCountAll={countAll}
            notice={
              refused && (
                <ErrorCallout
                  title={
                    refused.commit
                      ? "The transaction was not committed"
                      : "The transaction was not rolled back"
                  }
                  error={refused.error}
                >
                  <wa-button size="s" appearance="plain" onClick={() => setRefused(null)}>
                    Dismiss
                  </wa-button>
                </ErrorCallout>
              )
            }
          />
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
      {naming !== null && (
        <SaveQueryDialog
          sql={tab.sql}
          name={naming}
          onClose={() => setNaming(null)}
          onSaved={(q) => {
            store.updateQuery(tab.id, { savedId: q.id, title: q.name });
            setNaming(null);
          }}
        />
      )}
    </div>
  );
}
