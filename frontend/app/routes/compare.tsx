import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faCodeCompare } from "@fortawesome/sharp-solid-svg-icons/faCodeCompare";
import { faEquals } from "@fortawesome/sharp-solid-svg-icons/faEquals";
import { faPlugCircleXmark } from "@fortawesome/sharp-solid-svg-icons/faPlugCircleXmark";
import { faRightLeft } from "@fortawesome/sharp-solid-svg-icons/faRightLeft";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { type ReactNode, useEffect, useMemo } from "react";
import { useLocation, useNavigate } from "react-router";

import { Differences } from "~/compare/differences";
import { byHand } from "~/compare/model";
import { type Picked, Sides } from "~/compare/sides";
import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { Capability, type Connection } from "~/gen/dbselect/v1/connection_pb";
import { client } from "~/lib/api";
import { can, engineName, lacks } from "~/lib/engine";
import { catalogQuery, label, rememberConnection, useSession } from "~/lib/session";
import { countOf } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import {
  compareHref,
  comparisonOf,
  tabShown,
  type Comparison,
  type WorkspaceStore,
} from "~/workspace/store";

/** OFFERED is how many of the source's schemas a compare with none picked offers to start from. */
const OFFERED = 6;

/** named is a schema as a compare names it: by its connection too, where the other side's is another. */
function named(connection: Connection | undefined, schema: string, other: Connection | undefined) {
  return connection && other && connection.id !== other.id
    ? `${label(connection)}.${schema}`
    : schema;
}

/** openLabel is the name an open compare's tab already has for its source, for one whose connection has closed. */
function openLabel(
  store: WorkspaceStore,
  connectionId: string,
  location: { pathname: string; search: string },
) {
  const tab = store.snapshot().find((t) => tabShown(connectionId, t, location));
  return tab?.kind === "compare" ? tab.sourceLabel : "";
}

/**
 * CompareTab is a schema compare: what the target schema lacks or has otherwise than the source, each difference
 * with a box, and the statements that bring the target to the source. It is a tab of its target's workspace,
 * since that is the database its statements change: picking another connection's schema as the target, or
 * swapping the sides of two connections, moves it to that connection's workspace.
 */
export default function CompareTab() {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const location = useLocation();
  const asked = useMemo(() => comparisonOf(location.search), [location.search]);
  const peers = (useSession().data?.connections ?? [connection]).filter(
    (c) => c.engine === connection.engine,
  );
  const catalog = useQuery(catalogQuery(connection.id, false));
  const fallback =
    connection.defaultSchema || catalog.data?.schemas.find((s) => !s.system)?.name || "";

  // The workspace's own connection as a source has no name, so one compare has one address.
  const comparison = useMemo<Comparison>(
    () => ({
      source: asked.source === connection.id ? "" : asked.source,
      sourceSchema: asked.sourceSchema,
      targetSchema: asked.targetSchema || fallback,
    }),
    [asked, connection.id, fallback],
  );
  const href = compareHref(connection.id, comparison);
  const stale =
    asked.source !== comparison.source || asked.targetSchema !== comparison.targetSchema;
  useEffect(() => {
    if (stale) {
      void navigate(href, { replace: true });
    }
  }, [stale, href, navigate]);

  const source =
    comparison.source === "" ? connection : peers.find((c) => c.id === comparison.source);
  const sourceLabel =
    comparison.source === ""
      ? ""
      : source
        ? label(source)
        : openLabel(store, connection.id, location);
  // A compare is a tab once its target is known: the default schema may wait for the catalog.
  const settled = comparison.targetSchema !== "" || !catalog.isPending;
  useEffect(() => {
    if (settled) {
      store.openCompare(comparison, sourceLabel);
    }
  }, [store, comparison, sourceLabel, settled]);

  /** pick opens the compare of other schemas in this one's place, in the workspace of whichever is its target. */
  const pick = (next: Picked) => {
    const to: Comparison = {
      source: next.source === next.target ? "" : next.source,
      sourceSchema: next.sourceSchema,
      targetSchema: next.targetSchema,
    };
    const shown = store.snapshot().find((t) => tabShown(connection.id, t, location));
    if (next.target === connection.id) {
      const peer = peers.find((c) => c.id === to.source);
      store.openCompare(to, peer ? label(peer) : "", shown?.id);
      void navigate(compareHref(connection.id, to), { replace: true });
      return;
    }
    if (shown) {
      store.close(shown.id);
    }
    rememberConnection(next.target);
    void navigate(compareHref(next.target, to), { viewTransition: true });
  };

  if (!can(connection, Capability.SCHEMA_COMPARE)) {
    return (
      <div className="tab-pane compare-pane">
        <Head />
        <div className="pane-state">
          <EmptyState icon={faCodeCompare} title="No schema compare on this connection">
            {lacks(connection, Capability.SCHEMA_COMPARE)}
          </EmptyState>
        </div>
      </div>
    );
  }
  return (
    <Compared
      key={href}
      comparison={comparison}
      source={source}
      peers={peers}
      targetSchemas={catalog.data?.schemas.map((s) => s.name)}
      onPick={pick}
    />
  );
}

function Head({ children }: { children?: ReactNode }) {
  return (
    <header className="pane-head">
      <FontAwesomeIcon icon={faCodeCompare} className="pane-icon" />
      <h1 className="pane-title pane-title-fixed">Compare schemas</h1>
      {children}
    </header>
  );
}

function Compared({
  comparison,
  source,
  peers,
  targetSchemas,
  onPick,
}: {
  comparison: Comparison;
  /** source is the source's connection, or nothing once it has closed. */
  source: Connection | undefined;
  peers: Connection[];
  targetSchemas: string[] | undefined;
  onPick: (next: Picked) => void;
}) {
  const { connection } = useWorkspace();
  const { sourceSchema, targetSchema } = comparison;
  const sourceCatalog = useQuery({
    ...catalogQuery(source?.id ?? "", false),
    enabled: source !== undefined,
  });
  const sourceSchemas = sourceCatalog.data?.schemas.map((s) => s.name);

  const picked = source !== undefined && sourceSchema !== "" && targetSchema !== "";
  const same = picked && source.id === connection.id && sourceSchema === targetSchema;
  const sourceName = named(source, sourceSchema, connection);
  const targetName = named(connection, targetSchema, source);
  const compare = useQuery({
    queryKey: ["compare", source?.id, sourceSchema, connection.id, targetSchema],
    queryFn: ({ signal }) =>
      client.compareSchemas(
        {
          source: { connectionId: source?.id, schema: sourceSchema },
          target: { connectionId: connection.id, schema: targetSchema },
        },
        { signal },
      ),
    enabled: picked && !same,
    // A compare is what the two schemas were when they were read, and its statements are written from that: a
    // tab come back to after a minute reads them again, and the head says when they were read.
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  });
  const differences = compare.data?.differences;
  const again = () => void compare.refetch();
  const swap = () =>
    source &&
    onPick({
      source: connection.id,
      sourceSchema: targetSchema,
      target: source.id,
      targetSchema: sourceSchema,
    });

  useCommands((): Command[] => [
    ...(picked && !same
      ? [
          {
            id: "compare:again",
            group: "This compare",
            label: "Compare again",
            detail: `${sourceName} → ${targetName}`,
            icon: faArrowsRotate,
            keywords: "refresh reload read schemas diff",
            run: again,
          },
          {
            id: "compare:swap",
            group: "This compare",
            label: "Swap source and target",
            detail: `${targetName} → ${sourceName}`,
            icon: faRightLeft,
            keywords: "reverse direction",
            run: swap,
          },
        ]
      : []),
  ]);

  // The source's first schemas, where a compare most often starts: staging beside live in one database.
  const offered = (sourceSchemas ?? [])
    .filter((s) => source?.id !== connection.id || s !== targetSchema)
    .slice(0, OFFERED);
  const made = differences ? byHand(differences) : 0;

  return (
    <div
      className="tab-pane compare-pane"
      data-busy={compare.isFetching ? "true" : undefined}
      aria-busy={compare.isFetching}
    >
      <Head>
        <div className="pane-facts">
          {differences && differences.length > 0 && (
            <span>{countOf(differences.length, "difference")}</span>
          )}
          {made > 0 && <span>{made} made by hand</span>}
          {differences && (
            <span>read at {new Date(compare.dataUpdatedAt).toLocaleTimeString()}</span>
          )}
        </div>
      </Head>
      <Sides
        comparison={comparison}
        target={connection}
        source={source}
        peers={peers}
        sourceSchemas={sourceSchemas}
        targetSchemas={targetSchemas}
        swappable={picked && !same}
        onPick={onPick}
        onSwap={swap}
      />
      {source === undefined ? (
        <div className="pane-state">
          <EmptyState icon={faPlugCircleXmark} title="The source's connection has closed">
            A compare reads both schemas as they are now, so both connections stay open. Pick an
            open connection as the source above, or open that database again from the connection's
            menu, All connections.
          </EmptyState>
        </div>
      ) : sourceSchema === "" || targetSchema === "" ? (
        <div className="pane-state">
          <EmptyState
            icon={faCodeCompare}
            title={targetSchema === "" ? "Pick the two schemas" : "Pick the source schema"}
            actions={offered.map((schema) => (
              <wa-button
                key={schema}
                size="s"
                appearance="outlined"
                className="mono"
                onClick={() =>
                  onPick({
                    source: source.id,
                    sourceSchema: schema,
                    target: connection.id,
                    targetSchema,
                  })
                }
              >
                {schema}
              </wa-button>
            ))}
          >
            dbSelect lists what {targetSchema === "" ? "the target" : <b>{targetSchema}</b>} lacks
            or has otherwise than the source, and writes the statements that bring it to the source:
            nothing runs until you say so. The source is a schema of this connection or of any other
            open {engineName(connection.engine)} connection.
          </EmptyState>
        </div>
      ) : same ? (
        <div className="pane-state">
          <EmptyState icon={faEquals} title="The source and the target are one schema">
            Pick another schema on either side: a schema has no difference from itself.
          </EmptyState>
        </div>
      ) : compare.isPending ? (
        <div className="pane-state compare-reading">
          <Busy>
            Reading {sourceName} and {targetName}…
          </Busy>
          <div className="compare-skeleton" aria-hidden="true">
            {Array.from({ length: 6 }, (_, i) => (
              <wa-skeleton key={i} effect="sheen"></wa-skeleton>
            ))}
          </div>
        </div>
      ) : compare.error ? (
        <div className="pane-state">
          <ErrorCallout
            title="The schemas could not be compared"
            error={compare.error}
            onRetry={again}
            retrying={compare.isFetching}
          />
        </div>
      ) : differences === undefined || differences.length === 0 ? (
        <div className="pane-state">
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
            {targetName} has every table, view, and sequence of {sourceName}, and nothing more:
            their columns, keys, checks, indexes, triggers, and comments are the same.
          </EmptyState>
        </div>
      ) : (
        <Differences
          differences={differences}
          targetName={targetName}
          targetSchema={targetSchema}
          comparing={compare.isFetching}
          onCompare={() => compare.refetch()}
        />
      )}
    </div>
  );
}
