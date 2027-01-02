import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faEye } from "@fortawesome/sharp-solid-svg-icons/faEye";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faMagnifyingGlassChart } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassChart";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faSquare } from "@fortawesome/sharp-solid-svg-icons/faSquare";
import { faSquareCheck } from "@fortawesome/sharp-solid-svg-icons/faSquareCheck";
import { faStopwatch } from "@fortawesome/sharp-solid-svg-icons/faStopwatch";
import { create } from "@bufbuild/protobuf";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { FilterField } from "~/components/filter-field";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import {
  type IndexFinding,
  IndexReportSchema,
  type QueryStatistic,
} from "~/gen/dbselect/v1/index_report_pb";
import { downloadFile } from "~/lib/download";
import { catalogQuery, useSavedConnections } from "~/lib/session";
import { countOf, formatCount } from "~/lib/text";
import { FindingItem } from "~/report/finding-item";
import { PassedOver, PlanSlowest, ToPlan } from "~/report/missing";
import {
  countsOf,
  fileName,
  fileText,
  formText,
  formWhy,
  keyOf,
  matches,
  noCounters,
  pickedOf,
  plans,
  queryKey,
  sectionsOf,
  sharedCautions,
  stepText,
} from "~/report/model";
import { ReportBar } from "~/report/report-bar";
import { SlowQueries } from "~/report/slow-queries";
import { reportStore, toggled, useReport } from "~/report/store";
import { WhatWasRead } from "~/report/what-was-read";
import { running } from "~/tools/lifecycle";
import { useWorkspace } from "~/workspace/context";

/** DRAWN is how many findings a section draws at first, and how many more each time it is asked. */
const DRAWN = 100;

/** family is an engine as its replicas may be saved: a MariaDB server is reached as MySQL's too. */
const family = (engine: Engine) => (engine === Engine.MARIADB ? Engine.MYSQL : engine);

export default function IndexReportTab() {
  const { connection, store: tabs } = useWorkspace();
  useEffect(() => {
    tabs.openIndexReport();
  }, [tabs]);
  const store = reportStore(connection.id);
  const state = useReport(store);
  const { run, checked, hidden, showHidden, opened, form, needle, measuring } = state;
  const { planning, suggested } = state;
  const read = state.report;
  // A query may be planned with no report read: what it lacks is then all there is.
  const report = useMemo(
    () =>
      read ??
      (suggested || planning.phase !== "idle"
        ? create(IndexReportSchema, {
            readTime: suggested?.found.readTime,
            forms: suggested?.found.forms,
          })
        : undefined),
    [read, suggested, planning.phase],
  );

  const title = useRef<HTMLHeadingElement>(null);
  const [drawn, setDrawn] = useState<Partial<Record<string, number>>>({});
  const catalog = useQuery(catalogQuery(connection.id, false));
  const saved = useSavedConnections();
  const names = useMemo(
    () => (catalog.data?.schemas ?? []).filter((s) => !s.system).map((s) => s.name),
    [catalog.data],
  );
  const schemas = useMemo(
    () => (state.schemas ? names.filter((s) => state.schemas!.includes(s)) : names),
    [state.schemas, names],
  );
  const replicas = (saved.data?.connections ?? []).filter(
    (c) => family(c.engine) === family(connection.engine) && c.name !== connection.savedName,
  );
  const busy = running(run);
  const name = connection.savedName || connection.database || connection.host || connection.file;

  const start = () => {
    const first = read === undefined;
    store.start(schemas, (ended) => {
      if (ended.phase === "cancelled") {
        notify("The report was cancelled. Nothing was changed.", "neutral");
      }
      // The button that was pressed is gone with the empty state.
      if (first && ended.phase === "done") {
        requestAnimationFrame(() => title.current?.focus());
      }
    });
  };

  const sections = useMemo(
    () =>
      report
        ? sectionsOf(
            report,
            connection.engine,
            (f) => matches(f, needle) && (showHidden || !hidden.has(keyOf(f))),
            suggested?.found,
          ).filter((s) => read !== undefined || s.id === "missing")
        : [],
    [report, read, connection.engine, needle, showHidden, hidden, suggested],
  );
  const shown = sections.flatMap((s) => s.findings);
  const findings = [...(read?.findings ?? []), ...(suggested?.found.findings ?? [])];
  const picked = findings.filter((f) => checked.has(keyOf(f)));
  const away = findings.filter((f) => hidden.has(keyOf(f))).length;
  const listed = [...(report?.queries?.queries ?? []), ...(measuring.found?.queries ?? [])];
  const withText = [
    ...new Map(
      listed.filter((q) => state.withText.has(queryKey(q))).map((q) => [queryKey(q), q]),
    ).values(),
  ];
  const statements = pickedOf(picked, form).map((p) => p.statement);
  const text =
    report && (picked.length > 0 || withText.length > 0)
      ? fileText({ connection: name, report, findings: picked, form, queries: withText })
      : "";
  const save = () => {
    downloadFile(fileName(name, new Date()), "application/sql", text);
    notify(`Saved ${countOf(statements.length, "statement")}. Nothing was changed in ${name}.`);
  };
  const checkAll = () =>
    store.set({
      checked: new Set([
        ...checked,
        ...shown.filter((f) => f.statements.length > 0).map((f) => keyOf(f)),
      ]),
    });
  const checkNone = () => store.set({ checked: new Set(), withText: new Set() });
  const goTo = (id: string) => {
    const head = document.getElementById(`report-${id}`);
    head?.scrollIntoView({ block: "start" });
    head?.focus({ preventScroll: true });
  };
  const planOne = (q: QueryStatistic) => {
    const allMillis = (measuring.found ?? read?.queries)?.allMillis;
    store.plan({ queries: [q], allMillis });
    goTo("missing");
  };
  // Asked from a query tab, the planning began before there was anything to show it in.
  const arrived = useRef(running(planning));
  useEffect(() => {
    if (arrived.current) {
      arrived.current = false;
      goTo("missing");
    }
  }, []);
  const hide = (list: readonly IndexFinding[], f: IndexFinding, section: string, on: boolean) => {
    const key = keyOf(f);
    const next = list[list.indexOf(f) + 1];
    store.set({ hidden: toggled(hidden, key, on), checked: toggled(checked, key, false) });
    if (!on || showHidden) {
      return;
    }
    requestAnimationFrame(() => {
      const row = next && document.getElementById(`finding-${keyOf(next)}`);
      const box = row?.querySelector<HTMLElement>("wa-checkbox, wa-button");
      (box ?? document.getElementById(`report-${section}`))?.focus();
    });
  };

  const counted = report?.indexUse?.kept === true;
  const queriesDrawn = report !== undefined && counted;
  const tools: ToolbarItem[] = [
    ...(report
      ? [
          {
            id: "again",
            label: read ? "Run again" : "Run report",
            icon: read ? faArrowsRotate : faPlay,
            place: "pinned" as const,
            loading: busy,
            disabled: schemas.length === 0,
            why: "Read the statistics and the catalog again. Nothing is changed.",
            onSelect: start,
          },
        ]
      : []),
    {
      id: "schemas",
      label: "Schemas",
      suffix: ` ${formatCount(schemas.length)}`,
      keep: 3,
      disabled: busy || names.length === 0,
      why: "The schemas whose indexes are read",
      choices: names.map((s) => ({
        id: s,
        label: s,
        checked: schemas.includes(s),
        stays: true,
        onSelect: () =>
          store.set({
            schemas: schemas.includes(s) ? schemas.filter((x) => x !== s) : [...schemas, s],
          }),
      })),
    },
    ...(connection.engine !== Engine.SQLITE && replicas.length > 0
      ? [
          {
            id: "replicas",
            label: "Replicas",
            suffix: state.replicas.length > 0 ? ` ${formatCount(state.replicas.length)}` : "",
            keep: 2,
            disabled: busy,
            why: "Count index use on these servers too: an index is unused only if no server read it",
            choices: replicas.map((c) => ({
              id: c.name,
              label: c.name,
              checked: state.replicas.includes(c.name),
              stays: true,
              onSelect: () =>
                store.set({
                  replicas: state.replicas.includes(c.name)
                    ? state.replicas.filter((x) => x !== c.name)
                    : [...state.replicas, c.name],
                }),
            })),
          },
        ]
      : []),
    ...(report
      ? [
          {
            id: "filter",
            grow: true,
            basis: 9,
            slot: (
              <FilterField
                label="Filter the findings"
                placeholder="Filter by table, index, or query…"
                value={needle}
                onChange={(value) => store.set({ needle: value })}
              />
            ),
          },
          {
            id: "go",
            label: "Go to",
            keep: 1,
            choices: [
              ...(read
                ? [{ id: "read", label: "What was read", onSelect: () => goTo("read") }]
                : []),
              ...sections.map((s) => ({
                id: s.id,
                label: s.title,
                hint: formatCount(s.findings.length),
                onSelect: () => goTo(s.id),
              })),
              ...(queriesDrawn
                ? [
                    {
                      id: "queries",
                      label: "Slowest queries",
                      hint: formatCount(report.queries?.queries.length ?? 0),
                      onSelect: () => goTo("queries"),
                    },
                  ]
                : []),
            ],
          },
          ...(report.forms.length > 1
            ? [
                {
                  id: "form",
                  label: "Statements",
                  place: "more" as const,
                  why: formWhy(form),
                  choices: report.forms.map((f) => ({
                    id: String(f),
                    label: formText(f, connection.engine),
                    checked: f === form,
                    onSelect: () => store.set({ form: f }),
                  })),
                },
              ]
            : []),
          {
            id: "all",
            label: "Check all",
            icon: faSquareCheck,
            place: "more" as const,
            why: "Every finding shown that has a statement",
            disabled: busy,
            onSelect: checkAll,
          },
          {
            id: "none",
            label: "Check none",
            icon: faSquare,
            place: "more" as const,
            disabled: busy,
            onSelect: checkNone,
          },
          {
            id: "hidden",
            label: showHidden ? "Leave out hidden findings" : "Show hidden findings",
            icon: faEye,
            place: "more" as const,
            disabled: away === 0,
            onSelect: () => store.set({ showHidden: !showHidden }),
          },
        ]
      : []),
  ];

  useCommands((): Command[] => {
    const command = (id: string, label: string, icon: Command["icon"], go: () => void) => ({
      id: `report:${id}`,
      group: "Index report",
      label,
      icon,
      run: go,
    });
    return [
      ...(busy || schemas.length === 0 ? [] : [command("run", "Run report", faPlay, start)]),
      ...(report
        ? [
            ...(report.queries && !measuring.busy
              ? [
                  command(
                    "measure",
                    "Measure slow queries now",
                    faStopwatch,
                    () => void store.measure(),
                  ),
                ]
              : []),
            command("all", "Check all", faSquareCheck, checkAll),
            command("none", "Check none", faSquare, checkNone),
            ...(text === ""
              ? []
              : [command("save", "Save checked findings as SQL", faFloppyDisk, save)]),
            ...(away > 0
              ? [
                  command(
                    "hidden",
                    showHidden ? "Leave out hidden findings" : "Show hidden findings",
                    faEye,
                    () => store.set({ showHidden: !showHidden }),
                  ),
                ]
              : []),
          ]
        : []),
    ];
  });

  const end = [
    needle.trim() !== "" && `${formatCount(shown.length)} of ${formatCount(findings.length)} shown`,
    away > 0 && `${formatCount(away)} hidden`,
  ].filter((said) => said !== false);
  const failure = run.phase === "failed" && (
    <div className="pane-alert">
      <ErrorCallout title="The report could not be read" error={run.error} onRetry={start} />
    </div>
  );
  const waiting = busy && (
    <div className="report-wait">
      <Busy>
        {run.phase === "cancelling" ? "Cancelling…" : stepText(run.progress, schemas.length)}
      </Busy>
      <wa-button
        size="s"
        appearance="outlined"
        disabled={run.phase === "cancelling"}
        onClick={() => store.cancel()}
      >
        Cancel
      </wa-button>
    </div>
  );

  return (
    <div className="tab-pane report-tab">
      <div className="pane-head">
        <FontAwesomeIcon icon={faMagnifyingGlassChart} className="pane-icon" />
        <h1 ref={title} tabIndex={-1} className="pane-title pane-title-fixed">
          Index report
        </h1>
        {(read || suggested) && (
          <span className={findings.length === 0 ? "chip chip-quiet" : "chip"}>
            {findings.length === 0 ? "no findings" : countOf(findings.length, "finding")}
          </span>
        )}
        {report && report.gaps.length > 0 && (
          <span className="chip chip-warning">{formatCount(report.gaps.length)} not read</span>
        )}
        <div className="pane-facts">
          <span>{connection.serverVersion}</span>
          {report?.readTime && (
            <span>read {timestampDate(report.readTime).toLocaleTimeString()}</span>
          )}
        </div>
      </div>
      <Toolbar
        label="Index report"
        items={tools}
        end={end.length > 0 ? <span role="status">{end.join(", ")}</span> : undefined}
      />
      {failure}
      {waiting}
      {!report ? (
        busy ? (
          <div className="sessions-wait" data-busy="true">
            {Array.from({ length: 6 }, (_, i) => (
              <wa-skeleton key={i} effect="sheen"></wa-skeleton>
            ))}
          </div>
        ) : (
          <div className="pane-state">
            <EmptyState
              icon={faMagnifyingGlassChart}
              title="Nothing has been read yet"
              actions={
                <wa-button
                  variant="brand"
                  className="cta"
                  disabled={schemas.length === 0}
                  onClick={start}
                >
                  Run report
                </wa-button>
              }
            >
              The report reads the statistics this server already keeps, and its catalog. It reads
              no table, runs no query, and changes nothing. It runs only when you press Run report.
            </EmptyState>
          </div>
        )
      ) : (
        <>
          <div className="pane-scroll report-scroll" data-busy={busy ? "true" : undefined}>
            {read && (
              <WhatWasRead
                report={read}
                replicas={state.replicas.length}
                notReplicas={state.notReplicas}
                onSay={(name, replica) =>
                  store.set({
                    notReplicas: replica
                      ? state.notReplicas.filter((x) => x !== name)
                      : [...state.notReplicas, name],
                  })
                }
              />
            )}
            {sections.map((section) => {
              const shared = sharedCautions(section.findings);
              const planned = section.id === "missing" && plans(connection.engine);
              return (
                <section
                  key={section.id}
                  className="report-section"
                  aria-labelledby={`report-${section.id}`}
                >
                  <div className="section-head">
                    <h2 id={`report-${section.id}`} tabIndex={-1}>
                      {section.title}
                    </h2>
                    {(!planned || suggested) && (
                      <span className="chip">{formatCount(section.findings.length)}</span>
                    )}
                    {planned && (
                      <PlanSlowest store={store} statistics={measuring.found ?? read?.queries} />
                    )}
                  </div>
                  {planned && (
                    <ToPlan
                      store={store}
                      statistics={measuring.found ?? read?.queries}
                      read={read !== undefined}
                    />
                  )}
                  {section.findings.length === 0 ? (
                    (!planned || (suggested && needle.trim() !== "")) && (
                      <p className="stage-note">
                        {needle.trim() !== "" ? `None matches “${needle.trim()}”.` : section.none}
                      </p>
                    )
                  ) : (
                    <>
                      {shared.map((said) => (
                        <p key={said} className="stage-note">
                          {said}
                        </p>
                      ))}
                      <ul
                        className="diff-list finding-list"
                        aria-label={section.title}
                        data-busy={planned && running(planning) ? "true" : undefined}
                      >
                        {section.findings.slice(0, drawn[section.id] ?? DRAWN).map((f) => {
                          const key = keyOf(f);
                          return (
                            <FindingItem
                              key={key}
                              id={`finding-${key}`}
                              finding={f}
                              report={report}
                              shared={shared}
                              allMillis={suggested?.allMillis ?? 0}
                              form={form}
                              checked={checked.has(key)}
                              hidden={hidden.has(key)}
                              open={opened.has(key)}
                              disabled={busy}
                              onCheck={(on) => store.set({ checked: toggled(checked, key, on) })}
                              onOpen={(on) => store.set({ opened: toggled(opened, key, on) })}
                              onHide={(on) => hide(section.findings, f, section.id, on)}
                            />
                          );
                        })}
                      </ul>
                    </>
                  )}
                  {section.findings.length > (drawn[section.id] ?? DRAWN) && (
                    <p className="sessions-more">
                      {`The first ${formatCount(drawn[section.id] ?? DRAWN)} are shown.`}
                      <wa-button
                        size="s"
                        appearance="outlined"
                        onClick={() =>
                          setDrawn({ ...drawn, [section.id]: (drawn[section.id] ?? DRAWN) + DRAWN })
                        }
                      >
                        Show more
                      </wa-button>
                    </p>
                  )}
                  {planned && suggested && (
                    <PassedOver
                      key={planning.startTime}
                      passed={suggested.found.passed}
                      open={suggested.found.findings.length === 0}
                    />
                  )}
                </section>
              );
            })}
            {queriesDrawn && noCounters(report, connection.engine) === "" && (
              <SlowQueries
                report={report}
                store={store}
                onPlan={plans(connection.engine) ? planOne : undefined}
              />
            )}
          </div>
          <ReportBar
            checked={picked.length}
            queries={withText.length}
            counts={countsOf(statements)}
            text={text}
            onSave={save}
          />
        </>
      )}
    </div>
  );
}
