import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCameraRetro } from "@fortawesome/sharp-solid-svg-icons/faCameraRetro";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faFilterSlash } from "@fortawesome/sharp-solid-svg-icons/faFilterSlash";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faSquare } from "@fortawesome/sharp-solid-svg-icons/faSquare";
import { faSquareCheck } from "@fortawesome/sharp-solid-svg-icons/faSquareCheck";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { keepPreviousData, useMutation, useQuery } from "@tanstack/react-query";
import { type ReactNode, useEffect, useId, useMemo, useRef, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { useLocation, useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { UsesUnread, useCompareUses } from "~/dependencies/difference-uses";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import type {
  SchemaChange,
  SchemaDifference,
  UncomparedRoutine,
} from "~/gen/dbselect/v1/schema_compare_pb";
import { alarms, type Judged, loudest } from "~/impact/impact";
import { ImpactChips, ImpactList, ImpactUnread, speaks } from "~/impact/impact-list";
import { useImpact } from "~/impact/use-impact";
import { client, queryErrorOf } from "~/lib/api";
import { can } from "~/lib/engine";
import { usePersistedNumber } from "~/lib/persist";
import { invalidateCatalog } from "~/lib/session";
import { countOf } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { openSnapshot, type Snapped } from "~/tools/open";
import { useConfirmedWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";
import { ApplyDialog } from "./apply-dialog";
import { FilterField } from "./filter-field";
import { GroupItem } from "./group-item";
import {
  appliable,
  changesOf,
  changesRoutine,
  chosen,
  grouped,
  matching,
  setAll,
  type Overrides,
} from "./model";
import { RoutineNotes } from "./routine-notes";

/**
 * kept holds each compare's turned boxes while the workspace is open, by its place: a visit to another tab keeps
 * them, as it keeps a table's pending changes. In memory alone.
 */
const kept = new Map<string, Overrides>();

/** snapshotFirst are the compares whose target is saved to a file before anything is applied to it, by place. */
const snapshotFirst = new Set<string>();

/**
 * Differences are a compare's result: every difference under its object with a box, ticked but for what drops or
 * may lose data, and under them what the ticked ones come to, their statements, Open as SQL, and Apply.
 */
export function Differences({
  differences,
  uncompared,
  targetName,
  targetSchema,
  comparing,
  onCompare,
  source,
  fromFile,
}: {
  differences: SchemaDifference[];
  /** uncompared are the functions and procedures of either side that are in no difference. */
  uncompared: UncomparedRoutine[];
  /** targetName is the target schema as the compare names it, by its connection too beside another's. */
  targetName: string;
  targetSchema: string;
  /** comparing is true while the schemas are read again. */
  comparing: boolean;
  onCompare: () => Promise<unknown>;
  /** source is the source where it is a connection's schema. */
  source: { connectionId: string; schema: string } | undefined;
  /**
   * fromFile is a source that is a file: its name, what is said of it over the list, and what Apply leaves out of
   * it. Its SQL is not of a database the customer has, so all of it is shown before any runs.
   */
  fromFile?: { name: string; lead: ReactNode; leaves: string; whole: boolean };
}) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const location = useLocation();
  const place = `${connection.id}${location.search}`;
  const [overrides, setOverrides] = useState<Overrides>(() => kept.get(place) ?? {});
  const turn = (next: Overrides) => {
    kept.set(place, next);
    setOverrides(next);
  };
  // The data view sends a table here to see how its two sides are built: the filter starts on it.
  const [needle, setNeedle] = useState(
    () => (location.state as { needle?: string } | null)?.needle ?? "",
  );
  const [sqlOpen, setSqlOpen] = usePersistedNumber("dbselect.compareSql", 0);
  const [confirming, setConfirming] = useState(false);
  const [saving, setSaving] = useState(() => snapshotFirst.has(place));
  const fold = useId();
  const applyId = useId();

  const shown = useMemo(() => matching(differences, needle), [differences, needle]);
  const groups = useMemo(() => grouped(shown), [shown]);
  const picked = useMemo(() => chosen(differences, overrides), [differences, overrides]);
  const changes = useMemo(() => changesOf(picked), [picked]);
  const able = differences.filter(appliable).length;
  const risky = picked.filter((d) => d.destructive);
  const transactional = can(connection, Capability.TRANSACTIONAL_DDL);
  const target = { connectionId: connection.id, schema: targetSchema };
  const uses = useCompareUses(targetSchema, differences, picked);
  const { remakeViews } = uses;
  const impact = useImpact(targetSchema, changes, false);
  const loud = alarms(impact.all);
  const impacts = useMemo(() => {
    // Each ticked difference is one change of the request, in its order.
    const byId = new Map<string, Judged>();
    for (const [index, j] of loudest(impact.all)) {
      const d = picked[index];
      if (d) byId.set(d.id, j);
    }
    return byId;
  }, [impact.all, picked]);
  const planned = (signal?: AbortSignal) =>
    client.applySchemaChanges({ target, changes, validateOnly: true, remakeViews }, { signal });
  const plan = () => planned().then((response) => response.statements);
  // A database that drops a routine to change it may lose its grants, which is said before anything is applied.
  const weighed = picked.some(changesRoutine);

  const statements = useQuery({
    queryKey: ["compare-plan", target, picked.map((d) => d.id), remakeViews],
    queryFn: ({ signal }) => planned(signal),
    enabled: (sqlOpen === 1 || weighed) && picked.length > 0,
    placeholderData: keepPreviousData,
    gcTime: 0,
  });
  const warnings = (weighed && statements.data?.warnings) || [];
  const reading = impact.reading || (weighed && statements.isFetching);
  const openSql = useMutation({
    mutationFn: () => plan(),
    onSuccess: (lines) =>
      navigate(tabHref(connection.id, store.newQueryTab(`${lines.join("\n")}\n`))),
  });
  const apply = useMutation({
    // Every way here has asked where the connection confirms writes: useConfirmedWrite, or the name typed.
    mutationFn: (sent: SchemaChange[]) =>
      client.applySchemaChanges({ target, changes: sent, writesConfirmed: true, remakeViews }),
    onSuccess: (response, sent) => {
      const applied = `Applied ${countOf(sent.length, "change")} to ${targetName}`;
      if (response.warnings.length > 0) {
        notify([`${applied}.`, ...response.warnings].join(" "), "warning", 15_000);
      } else {
        notify(applied);
      }
    },
    // Applied whole, in part, or not at all, the target is read again: the list is what is true of it now.
    onSettled: () => Promise.all([onCompare(), invalidateCatalog(connection.id)]),
  });
  const working = apply.isPending || comparing;
  const resetApply = apply.reset;
  const resetOpen = openSql.reset;
  useEffect(() => {
    // A box turned after a refusal answers it.
    resetApply();
    resetOpen();
  }, [overrides, resetApply, resetOpen]);

  const confirmed = useConfirmedWrite();
  const [asked, setAsked] = useState(false);
  // What drops, may lose data, blocks a table, or makes views again is asked about by name: that dialog is the confirmation.
  const ask = () =>
    risky.length > 0 || loud.length > 0 || warnings.length > 0 || remakeViews.length > 0 || fromFile
      ? setConfirming(true)
      : confirmed({
          title: `Apply ${countOf(changes.length, "change")} to ${targetName}`,
          confirmLabel: "Apply",
          lead: "This will run:",
          statements: plan,
          run: () => apply.mutate(changes),
        });
  // The file is written before anything is asked, and nothing is applied where it is not.
  const begin = () => {
    if (saving) {
      openSnapshot({ schema: targetSchema, onSaved: ask });
    } else {
      ask();
    }
  };
  const snapshots: { id: string; of: string; snapped: Snapped }[] = [
    ...(source ? [{ id: "source", of: "source", snapped: source }] : []),
    { id: "target", of: "target", snapped: { schema: targetSchema } },
  ];
  const start = () => (reading ? setAsked(true) : begin());
  const begun = useRef(begin);
  useEffect(() => {
    begun.current = begin;
  });
  useEffect(() => {
    // Pressed before what the changes block and lose was known, Apply goes on once it is.
    if (asked && !reading) {
      setAsked(false);
      begun.current();
    }
  }, [asked, reading]);
  const checkAll = (drops: boolean) => turn(setAll(shown, overrides, true, !drops));
  const checkNone = () => turn(setAll(shown, overrides, false));
  const filtered = needle.trim() !== "";

  const items: ToolbarItem[] = [
    {
      id: "filter",
      grow: true,
      basis: 9,
      slot: (
        <FilterField
          label="Filter the differences"
          placeholder="Filter by table, column, or type…"
          value={needle}
          onChange={setNeedle}
        />
      ),
    },
    {
      id: "all",
      label: "Check all",
      icon: faSquareCheck,
      why: `Every difference${filtered ? " shown" : ""} that drops nothing and loses no data`,
      disabled: working,
      onSelect: () => checkAll(false),
    },
    {
      id: "none",
      label: "Check none",
      icon: faSquare,
      why: filtered ? "Untick every difference shown" : "Untick every difference",
      disabled: working,
      onSelect: () => checkNone(),
    },
    {
      id: "again",
      label: "Compare again",
      icon: faArrowsRotate,
      why: fromFile ? "Read the file and the schema again" : "Read both schemas again",
      loading: comparing && !apply.isPending,
      disabled: working,
      onSelect: () => void onCompare(),
    },
    {
      id: "drops",
      label: "Check drops too",
      icon: faTriangleExclamation,
      place: "more",
      why: "Everything dbSelect can apply, what drops or may lose data included",
      disabled: working,
      onSelect: () => checkAll(true),
    },
    ...snapshots.map(({ id, of, snapped }): ToolbarItem => ({
      id: `snapshot-${id}`,
      label: `Save snapshot of ${of}…`,
      icon: faCameraRetro,
      place: "more",
      why: `The structure of ${snapped.schema}, in a file to compare with later`,
      onSelect: () => openSnapshot(snapped),
    })),
  ];

  useCommands((): Command[] => [
    {
      id: "compare:all",
      group: "This compare",
      label: "Check all",
      icon: faSquareCheck,
      keywords: "tick select all",
      run: () => checkAll(false),
    },
    {
      id: "compare:none",
      group: "This compare",
      label: "Check none",
      icon: faSquare,
      keywords: "untick clear select none",
      run: () => checkNone(),
    },
    ...(picked.length > 0
      ? [
          {
            id: "compare:sql",
            group: "This compare",
            label: "Open as SQL",
            detail: countOf(picked.length, "change"),
            icon: faTerminal,
            keywords: "statements ddl query tab script",
            run: () => openSql.mutate(),
          },
        ]
      : []),
    ...(picked.length > 0 && !connection.readOnly && !working
      ? [
          {
            id: "compare:apply",
            group: "This compare",
            label: `Apply ${countOf(picked.length, "change")}`,
            detail: targetName,
            icon: faPlay,
            keywords: "run ddl migrate",
            run: start,
          },
        ]
      : []),
  ]);

  const refusal = queryErrorOf(apply.error);
  const lost = apply.error instanceof ConnectError && apply.error.code === Code.DataLoss;
  return (
    <>
      <Toolbar
        label="Differences"
        items={items}
        end={
          <span role="status">
            {picked.length} of {able} checked
          </span>
        }
      />
      <div className="pane-scroll compare-scroll">
        {fromFile?.lead}
        <RoutineNotes uncompared={uncompared} differences={differences} />
        <UsesUnread uses={uses} />
        {groups.length === 0 ? (
          <EmptyState
            icon={faFilterSlash}
            title="No difference matches"
            actions={
              <wa-button appearance="outlined" onClick={() => setNeedle("")}>
                Clear the filter
              </wa-button>
            }
          >
            None of the {countOf(differences.length, "difference")} names “{needle.trim()}”.
          </EmptyState>
        ) : (
          <ul className="diff-list" aria-label="Differences">
            {groups.map((group) => (
              <GroupItem
                key={group.key}
                group={group}
                overrides={overrides}
                uses={uses}
                impacts={impacts}
                disabled={working}
                onTurn={turn}
              />
            ))}
          </ul>
        )}
      </div>
      <section
        className="compare-bar"
        aria-label="Checked changes"
        data-busy={apply.isPending ? "true" : undefined}
      >
        {(sqlOpen === 1 || apply.error || openSql.error) && (
          <div className="compare-bar-body">
            {apply.error && (
              <ErrorCallout
                title={
                  lost
                    ? `A function or a procedure of ${targetName} was dropped and could not be put back`
                    : (refusal?.applied ?? 0) > 0
                      ? `${targetName} was changed in part. The next statement was refused`
                      : `Nothing was changed in ${targetName}`
                }
                error={apply.error}
              />
            )}
            {openSql.error && (
              <ErrorCallout
                title="The statements could not be written"
                error={openSql.error}
                onRetry={() => openSql.mutate()}
              />
            )}
            {sqlOpen === 1 && (
              <div id={fold} className="compare-sql">
                <ImpactUnread impact={impact} />
                {speaks(impact) && (
                  <ImpactList
                    impact={impact}
                    label="What the checked changes block"
                    loudOnly
                    where={` in ${targetName}`}
                    after="uncheck it here"
                  />
                )}
                {picked.length === 0 ? (
                  <p className="stage-note">Check a difference to read its statements.</p>
                ) : statements.error ? (
                  <ErrorCallout
                    title="The statements could not be written"
                    error={statements.error}
                    onRetry={() => void statements.refetch()}
                    retrying={statements.isFetching}
                  />
                ) : statements.data ? (
                  <SqlText
                    text={statements.data.statements.join("\n")}
                    label="Statements of the checked changes"
                    className="compare-statements"
                  />
                ) : (
                  <Busy>Writing the statements…</Busy>
                )}
              </div>
            )}
          </div>
        )}
        <div className="compare-strip">
          <strong className="compare-count">
            {picked.length === 0
              ? "Nothing checked"
              : `${countOf(picked.length, "change")} checked`}
          </strong>
          {risky.length > 0 && (
            <span className="chip chip-danger">
              <FontAwesomeIcon icon={faTriangleExclamation} />
              {risky.length} destructive
            </span>
          )}
          <ImpactChips
            impact={impact}
            open={sqlOpen === 1}
            onToggle={() => setSqlOpen(sqlOpen === 1 ? 0 : 1)}
            counted
          />
          <wa-button
            size="s"
            appearance="plain"
            aria-expanded={sqlOpen === 1}
            aria-controls={sqlOpen === 1 ? fold : undefined}
            onClick={() => setSqlOpen(sqlOpen === 1 ? 0 : 1)}
          >
            <span slot="start">
              <FontAwesomeIcon icon={sqlOpen === 1 ? faChevronDown : faChevronRight} />
            </span>
            SQL
          </wa-button>
          <span className="compare-space"></span>
          {connection.readOnly && (
            <span className="compare-why">
              This session is read-only, so nothing is applied from it.
            </span>
          )}
          {!connection.readOnly && (
            <wa-checkbox
              size="s"
              checked={saving}
              disabled={working}
              onInput={(e) => {
                const on = (e.target as WaCheckbox).checked;
                setSaving(on);
                if (on) {
                  snapshotFirst.add(place);
                } else {
                  snapshotFirst.delete(place);
                }
              }}
            >
              Save a snapshot of {targetName} first
            </wa-checkbox>
          )}
          <wa-button
            size="s"
            appearance="outlined"
            disabled={picked.length === 0}
            loading={openSql.isPending}
            onClick={() => openSql.mutate()}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faTerminal} />
            </span>
            Open as SQL
          </wa-button>
          {!connection.readOnly && (
            <>
              <wa-button
                id={applyId}
                size="s"
                variant="brand"
                className="cta"
                disabled={picked.length === 0 || comparing}
                loading={apply.isPending || asked}
                onClick={start}
              >
                Apply {picked.length === 0 ? "changes" : countOf(picked.length, "change")}
              </wa-button>
              <wa-tooltip for={applyId}>
                {picked.length === 0
                  ? "Check a difference to apply it"
                  : transactional
                    ? `Apply to ${targetName} in one transaction`
                    : `Apply to ${targetName} one statement at a time: this database cannot roll a schema change back`}
              </wa-tooltip>
            </>
          )}
        </div>
      </section>
      <ApplyDialog
        open={confirming}
        targetName={targetName}
        targetSchema={targetSchema}
        picked={picked}
        uses={uses}
        loud={loud}
        transactional={transactional}
        warnings={warnings}
        script={
          fromFile && {
            file: fromFile.name,
            leaves: fromFile.leaves,
            whole: fromFile.whole,
            statements: plan,
          }
        }
        onApply={() => {
          setConfirming(false);
          apply.mutate(changes);
        }}
        onClose={() => setConfirming(false)}
      />
    </>
  );
}
