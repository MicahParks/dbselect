import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { useNavigate } from "react-router";

import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { client } from "~/lib/api";
import { can } from "~/lib/engine";
import { countOf } from "~/lib/text";
import { running } from "~/tools/lifecycle";
import { useWorkspace } from "~/workspace/context";
import { compareHref, compareTabId } from "~/workspace/store";
import { listSpecs, pairsOf, scoped } from "./data-plan";
import { DataResults } from "./data-results";
import { sections } from "./data-run";
import { DataSetup } from "./data-setup";
import { dataCompare, placeOf, useDataState, type Sides } from "./data-store";
import { DataSynced } from "./data-synced";
import { CompareFrame, type Frame, Unpicked } from "./frame";

/**
 * DataView is a compare's data: the rows of the source's tables beside the target's, table by table, and the
 * rows checked written to the target. It compares two schemas of one engine or of two. Nothing is read of a
 * table's rows until the customer presses Compare, and everything of it is kept in memory alone, outside this
 * screen, so a compare or a sync goes on while another tab is shown.
 */
export function DataView({ frame }: { frame: Frame }) {
  const { connection } = useWorkspace();
  const navigate = useNavigate();
  const { comparison, source, picked } = frame;
  const { sourceSchema, targetSchema, table } = comparison;
  const store = dataCompare(placeOf(connection.id, compareTabId(comparison), table));
  const state = useDataState(store);
  const { run, sync } = state;
  const sourceId = source?.id ?? "";
  const sides = useMemo<Sides>(
    () => ({
      source: { connectionId: sourceId, schema: sourceSchema },
      target: { connectionId: connection.id, schema: targetSchema },
    }),
    [sourceId, sourceSchema, connection.id, targetSchema],
  );
  const specs = useMemo(() => listSpecs(state.narrowing), [state.narrowing]);
  // Listing reads both catalogs and no row. A pairing or a key changed lists again, and what was listed stays
  // drawn until it has.
  const listing = useQuery({
    queryKey: ["data-tables", sides, specs],
    queryFn: ({ signal }) => client.listDataTables({ ...sides, specs }, { signal }),
    enabled: picked,
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  });
  const tables = listing.data?.tables;
  const pairs = useMemo(
    () => pairsOf(scoped(tables ?? [], table), frame.same),
    [tables, table, frame.same],
  );
  // Where the two engines are one, how two tables are built is compared in the other view.
  const structureHref =
    source?.engine === connection.engine && can(connection, Capability.SCHEMA_COMPARE)
      ? compareHref(connection.id, { ...comparison, view: undefined, table: undefined })
      : undefined;
  const everyTable = () =>
    void navigate(compareHref(connection.id, { ...comparison, table: undefined }), {
      replace: true,
    });

  const stage = !picked
    ? "unpicked"
    : sync.phase === "done"
      ? "synced"
      : run.phase === "idle" || state.editing
        ? "setup"
        : "results";
  const differ = useMemo(() => sections(run, "").differ.length, [run]);
  return (
    <CompareFrame
      frame={frame}
      busy={running(run) || running(sync) || listing.isFetching}
      locked={running(sync)}
      stage={stage}
      facts={
        stage === "results" && run.phase === "done" ? (
          <>
            <span>
              {differ} of {countOf(run.tables.length, "table")}{" "}
              {differ === 1 ? "differs" : "differ"}
            </span>
            {run.readTime !== undefined && (
              <span>read at {new Date(run.readTime).toLocaleTimeString()}</span>
            )}
          </>
        ) : (
          stage === "setup" && tables && <span>{countOf(pairs.length, "table")}</span>
        )
      }
    >
      {stage === "unpicked" ? (
        <Unpicked frame={frame}>
          dbSelect compares the rows of{" "}
          {table === undefined ? (
            <>the tables of {targetSchema === "" ? "the target" : <b>{targetSchema}</b>}</>
          ) : (
            <>
              <b>{table}</b> in <b>{targetSchema}</b>
            </>
          )}{" "}
          with the source's, and writes the rows you check to the target. No row is read until you
          press Compare, and nothing is written until you say so. The source is a schema of this
          connection or of any other open one, of this engine or another.
        </Unpicked>
      ) : stage === "synced" ? (
        <DataSynced frame={frame} store={store} state={state} />
      ) : stage === "setup" ? (
        <DataSetup
          frame={frame}
          store={store}
          state={state}
          listing={listing}
          pairs={pairs}
          sides={sides}
          structureHref={structureHref}
          onEvery={everyTable}
        />
      ) : (
        <DataResults
          frame={frame}
          store={store}
          state={state}
          movesSequences={listing.data?.movesSequences ?? false}
        />
      )}
    </CompareFrame>
  );
}
