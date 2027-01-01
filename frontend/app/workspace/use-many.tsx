import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faDatabase } from "@fortawesome/sharp-solid-svg-icons/faDatabase";
import { faLayerGroup } from "@fortawesome/sharp-solid-svg-icons/faLayerGroup";
import { faRotateRight } from "@fortawesome/sharp-solid-svg-icons/faRotateRight";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useMemo, useState } from "react";

import { isAcross, MANY_ELSEWHERE } from "~/across/model";
import { ErrorCallout } from "~/components/error-callout";
import type { Command } from "~/components/palette";
import type { ToolbarItem } from "~/components/toolbar";
import type { RunTarget } from "~/editor/sql-editor";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { heldIn } from "~/lib/database-lists";
import { lacks } from "~/lib/engine";
import { identity, label, useSavedConnections } from "~/lib/session";
import { countOf, formatCount, listOf } from "~/lib/text";
import { ranStatement } from "~/tools/export";
import { useWorkspace } from "./context";
import { pushHistory } from "./history";
import { answered, lacking, namesOf, onMany, type Answer, type Named } from "./many";
import type { Only } from "./many-list";
import { useOfferedLists } from "./many-lists";
import { ManyPicker } from "./many-picker";
import { ManyResults } from "./many-results";
import { manyRuns, useManyRun, type ManyRun } from "./many-runs";
import type { Needs, Parameters } from "./parameters";
import type { Settled } from "./query-status";
import type { DatabaseRef, QueryTab } from "./store";
import { tabPlace } from "./tab-place";

/** ONE_STATEMENT is why Run all is off, and why its shortcut runs nothing. */
export const ONE_STATEMENT = "A run on many databases takes one statement";

/** Many is what a query tab holds of its runs on many databases. */
export interface Many {
  /** on are the databases Run runs on, or undefined where it is the tab's own alone. */
  on: Named[] | undefined;
  running: boolean;
  settled: Settled | undefined;
  /** going is what the wait says of the run. */
  going: ReactNode;
  start: (target: RunTarget, given: { parameters: Parameters; asWritten: boolean }) => void;
  cancel: () => void;
  /** chip says what Run runs on, beside it, and tool sets it. */
  chip: ToolbarItem[];
  tool: ToolbarItem[];
  commands: Command[];
  picker: ReactNode;
  /** refusal is why nothing ran, until something does. */
  refusal: ReactNode;
  forget: () => void;
  /** results are the last run's, where the tab last ran on many. */
  results: (waiting: boolean, notice: ReactNode) => ReactNode;
}

function goingText(run: ManyRun): string {
  const done = answered(run.answers);
  const failed = lacking(run.answers).length;
  const parts = [
    `${formatCount(done)} done`,
    ...(failed > 0 ? [`${formatCount(failed)} failed`] : []),
  ];
  return `Running on ${countOf(run.answers.length, "database")}: ${parts.join(", ")}`;
}

/**
 * useMany is a query tab's runs on many databases: which ones Run runs on, their last run, and why one was refused.
 * onNeeds is told of a run refused for its parameters, and runAlone runs a statement on the tab's own database.
 */
export function useMany(
  tab: QueryTab,
  onNeeds: (needs: Needs) => void,
  runAlone: (target: RunTarget) => void,
): Many {
  const { connection, store } = useWorkspace();
  const saved = useSavedConnections();
  const lists = useOfferedLists(saved.data?.connections);
  const run = useManyRun(tabPlace(connection.id, tab.id));
  const [picking, setPicking] = useState(false);
  const [only, setOnly] = useState<Only>("all");
  const [refused, setRefused] = useState<{ why: string; writes: boolean; target: RunTarget }>();
  const why = isAcross(connection) ? MANY_ELSEWHERE : lacks(connection, Capability.RUN_ON_MANY);
  const refs = why === "" ? onMany(tab.on) : undefined;
  const on = useMemo(() => {
    const names = refs && namesOf(refs, connection);
    return refs?.map((ref, i): Named => {
      const entry = saved.data?.connections.find((c) => c.name === ref.connection);
      return {
        ref,
        name: names![i]!,
        color: ref.connection === "" ? connection.color : (entry?.color ?? ""),
      };
    });
  }, [refs, connection, saved.data]);
  const running = run?.status === "running";
  const settled = useMemo(
    (): Settled | undefined =>
      run && run.status !== "running"
        ? {
            queryId: run.queryId,
            status:
              run.status === "cancelled"
                ? "cancelled"
                : run.error || lacking(run.answers).length > 0
                  ? "failed"
                  : "done",
            durationMs: run.durationMs,
          }
        : undefined,
    [run],
  );

  const use = (next: DatabaseRef[] | undefined) => {
    store.updateQuery(tab.id, { on: next });
    setPicking(false);
    setRefused(undefined);
  };
  const kept = (ran: ManyRun) => {
    const { sql, statement, answers } = ran;
    pushHistory(identity(connection), {
      sql: statement ? (ranStatement(sql, statement).text ?? sql) : sql,
      at: Date.now(),
      ok: ran.status === "done" && lacking(answers).length === 0,
      durationMs: Number(ran.durationMs),
      on: answers.length,
    });
  };
  const start: Many["start"] = (target, given) => {
    if (!on) {
      return;
    }
    setRefused(undefined);
    setOnly("all");
    void manyRuns.start(tab.id, connection.id, target, on, given).then((ran) => {
      if (!("kind" in ran)) {
        kept(ran);
      } else if (ran.kind === "needs") {
        onNeeds({ missing: ran.missing, unreadable: ran.unreadable, round: ran.at });
      } else {
        const writes = ran.kind === "writes";
        setRefused({ why: writes ? "" : ran.why, writes, target });
      }
    });
  };
  const again = (one?: Answer) => {
    void manyRuns.again(tab.id, connection.id, one).then((ran) => ran && kept(ran));
  };
  const count = on ? countOf(on.length, "database") : "";
  const alone = `Run it on ${label(connection)} alone`;

  const group = "This query";
  const commands: Command[] =
    why !== ""
      ? []
      : [
          {
            id: "query:many",
            group,
            label: "Run on many databases…",
            detail: on ? `now on ${count}` : "one statement that reads",
            icon: faLayerGroup,
            keywords: "tenants multiple servers every all",
            run: () => setPicking(true),
          },
          ...lists.map((list) => ({
            id: `query:many-list:${list.id}`,
            group,
            label: `Run on ${list.name}`,
            detail: countOf(list.databases.length, "database"),
            icon: faLayerGroup,
            keywords: "tenants many list",
            run: () => use(heldIn(list, connection.savedName)),
          })),
          ...(on
            ? [
                {
                  id: "query:many-clear",
                  group,
                  label: "Run on this database only",
                  detail: `not on ${count}`,
                  icon: faDatabase,
                  keywords: "tenants multiple clear single",
                  run: () => use(undefined),
                },
              ]
            : []),
          ...(run && !running && lacking(run.answers).length > 0
            ? [
                {
                  id: "query:many-again",
                  group,
                  label: "Run the failed again",
                  detail: `on ${countOf(lacking(run.answers).length, "database")}`,
                  icon: faRotateRight,
                  keywords: "retry tenants many",
                  run: () => again(),
                },
                {
                  id: "query:many-failed",
                  group,
                  label: "Show the failed databases",
                  icon: faTriangleExclamation,
                  keywords: "errors tenants many",
                  run: () => setOnly("failed"),
                },
              ]
            : []),
        ];

  return {
    on,
    running,
    settled,
    going: run && running && (
      <>
        <span className="many-going">{goingText(run)}</span>
        <span className="many-going-short" aria-hidden="true">
          {formatCount(answered(run.answers))} of {formatCount(run.answers.length)}
        </span>
      </>
    ),
    start,
    cancel: () => void manyRuns.cancel(tab.id, connection.id),
    chip: on
      ? [
          {
            id: "many",
            slot: (
              <button
                type="button"
                className="chip chip-menu many-chip"
                aria-label={`Runs on ${count}`}
                title={listOf([
                  ...on.slice(0, 8).map((n) => n.name),
                  ...(on.length > 8 ? [`${formatCount(on.length - 8)} more`] : []),
                ])}
                onClick={() => setPicking(true)}
              >
                <FontAwesomeIcon icon={faLayerGroup} />
                <span className="many-chip-long">on {count}</span>
                <span className="many-chip-short">{formatCount(on.length)}</span>
              </button>
            ),
          },
        ]
      : [],
    tool: [
      {
        id: "many-pick",
        label: "Run on many databases…",
        icon: faLayerGroup,
        place: "more",
        disabled: why !== "",
        why: why || "one statement that reads, on each",
        onSelect: () => setPicking(true),
      },
    ],
    commands,
    picker: picking && <ManyPicker on={refs} onUse={use} onClose={() => setPicking(false)} />,
    refusal: refused && (
      <ErrorCallout
        title={refused.writes ? "Nothing ran: this statement may write" : "Nothing ran"}
        error={
          refused.writes
            ? "A run on many databases only reads. It was sent to no database."
            : refused.why
        }
      >
        {refused.writes && (
          <wa-button
            size="s"
            appearance="plain"
            onClick={() => {
              setRefused(undefined);
              runAlone(refused.target);
            }}
          >
            {alone}
          </wa-button>
        )}
        <wa-button size="s" appearance="plain" onClick={() => setRefused(undefined)}>
          Dismiss
        </wa-button>
      </ErrorCallout>
    ),
    forget: () => {
      setRefused(undefined);
      manyRuns.forget(tabPlace(connection.id, tab.id));
    },
    results: (waiting, notice) =>
      run && (
        <ManyResults
          run={run}
          waiting={waiting}
          notice={notice}
          only={only}
          onOnly={setOnly}
          onAgain={again}
        />
      ),
  };
}
