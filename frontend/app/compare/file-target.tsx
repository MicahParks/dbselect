import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import { faArrowRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRight";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faCodeCompare } from "@fortawesome/sharp-solid-svg-icons/faCodeCompare";
import { faFilePen } from "@fortawesome/sharp-solid-svg-icons/faFilePen";
import { faFolderOpen } from "@fortawesome/sharp-solid-svg-icons/faFolderOpen";
import { faPlugCircleXmark } from "@fortawesome/sharp-solid-svg-icons/faPlugCircleXmark";
import { faRightLeft } from "@fortawesome/sharp-solid-svg-icons/faRightLeft";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { type ReactNode, useId, useMemo, useRef } from "react";
import { useLocation, useNavigate } from "react-router";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { Toolbar } from "~/components/toolbar";
import { traitsOf } from "~/connect/draft";
import { Capability, Engine } from "~/gen/dbselect/v1/connection_pb";
import type { SchemaDifference, UncomparedRoutine } from "~/gen/dbselect/v1/schema_compare_pb";
import { client } from "~/lib/api";
import { can } from "~/lib/engine";
import { usePersistedNumber } from "~/lib/persist";
import { catalogQuery, label, rememberConnection, useEngines, useSession } from "~/lib/session";
import { countOf } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { SpeaksContext } from "~/workspace/context";
import { compareHref } from "~/workspace/store";
import { CheckedCount, SqlToggle } from "./bar";
import { FileProblem, SnapshotFacts, SnapshotNotes, snapshotSays } from "./file-notes";
import { useFilePick } from "./file-pick";
import {
  type FileComparison,
  fileCompareHref,
  fileComparisonOf,
  snapshotFile,
  sourceKind,
} from "./files";
import { type Migrated, useMigration } from "./migration-dialog";
import { byHand } from "./model";
import { RoutineNotes } from "./routine-notes";
import { type Picked, Sides } from "./sides";
import { tickCommands, Ticked, TickList, tickTools, useTicks } from "./ticks";

const SNAPSHOT = sourceKind("snapshot");

/**
 * FileTarget compares a schema snapshot, as the target, with another or with an open connection's schema. Nothing is
 * applied to a file: what comes of it is a migration.
 */
export function FileTarget() {
  const navigate = useNavigate();
  const location = useLocation();
  const asked = useMemo(() => fileComparisonOf(location.search), [location.search]);
  const connections = useSession().data?.connections ?? [];
  const peers = connections.filter((c) => can(c, Capability.SCHEMA_COMPARE));
  const source = peers.find((c) => c.id === asked.source);
  const catalog = useQuery({
    ...catalogQuery(source?.id ?? "", false),
    enabled: source !== undefined,
  });
  const engines = useEngines().data?.engines ?? [];
  const file = useMemo(
    () => (asked.file === "" ? undefined : snapshotFile(asked.file)),
    [asked.file],
  );
  const into = useMemo(
    () => (asked.target === "" ? undefined : snapshotFile(asked.target)),
    [asked.target],
  );
  const picked =
    into !== undefined &&
    (file !== undefined || (source !== undefined && asked.sourceSchema !== ""));
  const same = file !== undefined && file.path === into?.path;
  const sourceName = file
    ? file.name
    : source
      ? `${label(source)}.${asked.sourceSchema}`
      : "the source";

  const go = (to: Partial<FileComparison>) =>
    void navigate(fileCompareHref({ ...asked, ...to }), { replace: true });
  const pick = (next: Picked) => {
    if (next.target !== "") {
      rememberConnection(next.target);
      const to = {
        source: next.source === next.target ? "" : next.source,
        sourceSchema: next.sourceSchema,
        targetSchema: "",
        ...(next.file ? { file: next.file } : {}),
      };
      void navigate(compareHref(next.target, to), { viewTransition: true });
      return;
    }
    const from = peers.find((c) => c.id === next.source);
    go({
      file: next.file?.path ?? "",
      source: next.source,
      sourceSchema: next.sourceSchema || (from?.defaultSchema ?? ""),
    });
  };
  const swap = () => {
    if (file && into) {
      go({ target: file.path, file: into.path });
    } else if (source && into) {
      const from = { format: SNAPSHOT.format, path: into.path };
      const to = { source: "", sourceSchema: "", targetSchema: asked.sourceSchema, file: from };
      rememberConnection(source.id);
      void navigate(compareHref(source.id, to), { viewTransition: true });
    }
  };
  const sourceSelect = useRef<WaSelect>(null);
  const back = () => sourceSelect.current?.focus();
  const sources = useFilePick((_, path) => go({ file: path, source: "", sourceSchema: "" }), back);
  const targets = useFilePick((_, path) => go({ target: path }), back, true);

  const compare = useQuery({
    queryKey: ["compare", "file", asked],
    queryFn: ({ signal }) =>
      client.compareSchemas(
        {
          source: file
            ? { case: "snapshot", value: { path: file.path } }
            : { case: "live", value: { connectionId: source?.id, schema: asked.sourceSchema } },
          targetSnapshot: { path: asked.target },
        },
        { signal },
      ),
    enabled: picked && !same,
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  });
  const again = () => void compare.refetch();
  const { file: fromReport, targetFile: report, uncompared = [] } = compare.data ?? {};
  const head = report?.snapshot;
  const broken = report?.problem
    ? { file: into, problem: report.problem, ask: targets.ask }
    : fromReport?.problem && { file, problem: fromReport.problem, ask: sources.ask };
  const differences = broken ? undefined : compare.data?.differences;
  const engine = head?.database ?? source?.engine ?? Engine.UNSPECIFIED;
  const dialect = traitsOf(engines, engine)?.editorDialect ?? "";
  const speaks = useMemo(() => ({ engine, dialect }), [engine, dialect]);

  useCommands((): Command[] =>
    picked && !same
      ? [
          {
            id: "compare:again",
            group: "This compare",
            label: "Compare again",
            detail: `${sourceName} → ${into.name}`,
            icon: faArrowsRotate,
            keywords: "refresh reload read schemas diff",
            run: again,
          },
          {
            id: "compare:swap",
            group: "This compare",
            label: "Swap source and target",
            detail: `${into.name} → ${sourceName}`,
            icon: faRightLeft,
            keywords: "reverse direction",
            run: swap,
          },
        ]
      : [],
  );

  const made = differences ? byHand(differences) : 0;
  const notes = report && (
    <>
      <SnapshotNotes
        report={report}
        targetName={sourceName}
        targetVersion={fromReport?.snapshot?.serverVersion ?? source?.serverVersion ?? ""}
        file={file !== undefined}
        side="source"
      />
      {fromReport?.snapshot && (
        <SnapshotNotes
          // What the versions of two files may differ in is said once.
          report={fromReport}
          targetName={into?.name ?? ""}
          targetVersion=""
          file
          unreadAlone
        />
      )}
    </>
  );
  const noted = (report && snapshotSays(report)) || (fromReport?.snapshot?.unread.length ?? 0) > 0;
  const choose = (what: "source" | "target", brand: boolean) => (
    <wa-button
      variant={brand ? "brand" : "neutral"}
      appearance={brand ? "accent" : "outlined"}
      onClick={() => (what === "source" ? sources : targets).ask(SNAPSHOT)}
    >
      <span slot="start">
        <FontAwesomeIcon icon={faFolderOpen} />
      </span>
      Choose the {what}…
    </wa-button>
  );

  let body: ReactNode;
  if (into === undefined) {
    body = (
      <State>
        <EmptyState
          icon={faCodeCompare}
          title="Pick the target snapshot"
          actions={choose("target", true)}
        >
          The target is the schema as it was: a file that <b>Save schema snapshot…</b> wrote. The
          source is the schema as it is to be: another snapshot, or a schema of an open connection.
          dbSelect lists what differs and writes the migration between the two.
        </EmptyState>
      </State>
    );
  } else if (asked.source !== "" && source === undefined) {
    body = (
      <State>
        <EmptyState icon={faPlugCircleXmark} title="The source's connection has closed">
          Pick another source above, or open that database again and come back.
        </EmptyState>
      </State>
    );
  } else if (!picked) {
    body = (
      <State>
        <EmptyState
          icon={faCodeCompare}
          title="Pick the source"
          actions={!source && choose("source", true)}
        >
          The up of the migration makes {into.name} the source, and the down takes it back.
          {source
            ? " Pick a schema of this connection above."
            : " Pick another snapshot, or an open connection above."}
        </EmptyState>
      </State>
    );
  } else if (same) {
    body = (
      <State>
        <EmptyState icon={faCodeCompare} title="The source and the target are one file">
          Pick another file on either side: a schema has no difference from itself.
        </EmptyState>
      </State>
    );
  } else if (compare.isPending) {
    body = (
      <div className="pane-state compare-reading">
        <Busy>Reading both sides…</Busy>
        <div className="compare-skeleton" aria-hidden="true">
          {Array.from({ length: 6 }, (_, i) => (
            <wa-skeleton key={i} effect="sheen"></wa-skeleton>
          ))}
        </div>
      </div>
    );
  } else if (compare.error) {
    body = (
      <State>
        <ErrorCallout
          title="The schemas could not be compared"
          error={compare.error}
          onRetry={again}
          retrying={compare.isFetching}
        />
      </State>
    );
  } else if (broken?.file) {
    body = (
      <State>
        <FileProblem
          file={broken.file}
          problem={broken.problem}
          reading={compare.isFetching}
          onAgain={again}
          onChoose={() => broken.ask(SNAPSHOT)}
        />
      </State>
    );
  } else if (differences === undefined || differences.length === 0) {
    body = (
      <div className={uncompared.length > 0 || noted ? "pane-scroll compare-scroll" : "pane-state"}>
        {notes}
        <RoutineNotes uncompared={uncompared} differences={[]} />
        <EmptyState
          icon={faCircleCheck}
          title="The schemas match"
          actions={
            <wa-button appearance="outlined" loading={compare.isFetching} onClick={again}>
              <span slot="start">
                <FontAwesomeIcon icon={faArrowsRotate} />
              </span>
              Compare again
            </wa-button>
          }
        >
          Every table, view, sequence, and routine of {sourceName} is as {into.name} holds it, so
          there is no migration to write.
        </EmptyState>
      </div>
    );
  } else {
    body = (
      <SpeaksContext value={speaks}>
        <FileDifferences
          key={location.search}
          place={`file${location.search}`}
          differences={differences}
          uncompared={uncompared}
          lead={notes}
          comparing={compare.isFetching}
          onCompare={again}
          source={{
            side: file
              ? { case: "snapshot", value: { path: file.path } }
              : { case: "live", value: { connectionId: source?.id, schema: asked.sourceSchema } },
          }}
          target={{ side: { case: "snapshot", value: { path: into.path } } }}
          schema={head?.schema ?? ""}
        />
      </SpeaksContext>
    );
  }

  return (
    <div
      className="tab-pane compare-pane"
      data-busy={compare.isFetching ? "true" : undefined}
      aria-busy={compare.isFetching}
    >
      <header className="pane-head compare-head">
        <FontAwesomeIcon icon={faCodeCompare} className="pane-icon" />
        <h1 className="pane-title pane-title-fixed">Compare</h1>
        <div className="pane-facts">
          {differences && differences.length > 0 && (
            <span>{countOf(differences.length, "difference")}</span>
          )}
          {made > 0 && <span>{made} made by hand</span>}
          {fromReport?.snapshot && (
            <>
              <SnapshotFacts head={fromReport.snapshot} />
              <FontAwesomeIcon icon={faArrowRight} />
            </>
          )}
          {head && <SnapshotFacts head={head} />}
        </div>
      </header>
      <Sides
        comparison={{ sourceSchema: asked.sourceSchema, targetSchema: "" }}
        target={undefined}
        into={into}
        source={source}
        unopened={asked.source !== "" && source === undefined}
        file={file}
        sourceSelect={sourceSelect}
        peers={peers}
        engines
        sourceSchemas={catalog.data?.schemas.map((s) => s.name)}
        targetSchemas={undefined}
        swappable={picked && !same}
        locked={false}
        onPick={pick}
        onFile={sources.ask}
        onTargetFile={targets.ask}
        onSwap={swap}
      />
      {body}
      {sources.dialog}
      {targets.dialog}
    </div>
  );
}

function State({ children }: { children: ReactNode }) {
  return <div className="pane-state">{children}</div>;
}

/** FileDifferences are the differences of a compare that applies nothing: ticked, read as SQL, and written as a migration. */
function FileDifferences({
  place,
  differences,
  uncompared,
  lead,
  comparing,
  onCompare,
  source,
  target,
  schema,
}: Pick<Migrated, "source" | "target" | "schema"> & {
  place: string;
  differences: SchemaDifference[];
  uncompared: UncomparedRoutine[];
  lead: ReactNode;
  comparing: boolean;
  onCompare: () => void;
}) {
  const ticks = useTicks(place, differences);
  const { picked } = ticks;
  const differenceIds = picked.map((d) => d.id);
  const risky = picked.filter((d) => d.destructive).length;
  const [sqlOpen, setSqlOpen] = usePersistedNumber("dbselect.compareSql", 0);
  const fold = useId();
  const migration = useMigration({ source, target, differenceIds, schema });
  const sql = useQuery({
    queryKey: ["migration-sql", source, target, differenceIds],
    queryFn: ({ signal }) =>
      client.writeSchemaMigration(
        { source, target, differenceIds, validateOnly: true },
        { signal },
      ),
    enabled: sqlOpen === 1 && picked.length > 0,
    placeholderData: keepPreviousData,
    gcTime: 0,
  });

  useCommands((): Command[] => [
    ...tickCommands(ticks),
    ...(picked.length > 0
      ? [
          {
            id: "compare:migration",
            group: "This compare",
            label: "Write migration…",
            detail: "up and down",
            icon: faFilePen,
            keywords: "sql files up down rollback script",
            run: migration.write,
          },
        ]
      : []),
  ]);

  return (
    <>
      <Toolbar
        label="Differences"
        items={tickTools(ticks, {
          disabled: comparing,
          comparing,
          again: { why: "Read both sides again", run: onCompare },
        })}
        end={<Ticked ticks={ticks} />}
      />
      <div className="pane-scroll compare-scroll">
        {lead}
        <RoutineNotes uncompared={uncompared} differences={differences} />
        <TickList ticks={ticks} disabled={comparing} />
      </div>
      <section className="compare-bar" aria-label="Checked changes">
        {sqlOpen === 1 && (
          <div className="compare-bar-body">
            <div id={fold} className="compare-sql">
              {picked.length === 0 ? (
                <p className="stage-note">Check a difference to read its statements.</p>
              ) : sql.error ? (
                <ErrorCallout
                  title="The statements could not be written"
                  error={sql.error}
                  onRetry={() => void sql.refetch()}
                  retrying={sql.isFetching}
                />
              ) : sql.data ? (
                <SqlText
                  text={sql.data.up?.sql ?? ""}
                  label="Statements of the checked changes"
                  className="compare-statements"
                  unseen
                />
              ) : (
                <Busy>Writing the statements…</Busy>
              )}
            </div>
          </div>
        )}
        <div className="compare-strip">
          <CheckedCount picked={picked.length} risky={risky} />
          <SqlToggle
            open={sqlOpen === 1}
            fold={fold}
            onToggle={() => setSqlOpen(sqlOpen === 1 ? 0 : 1)}
          />
          <span className="compare-space"></span>
          <span className="compare-why">Nothing is applied to a file.</span>
          <wa-button
            size="s"
            variant="brand"
            className="cta"
            disabled={picked.length === 0}
            onClick={migration.write}
          >
            Write migration…
          </wa-button>
        </div>
      </section>
      {migration.dialog}
    </>
  );
}
