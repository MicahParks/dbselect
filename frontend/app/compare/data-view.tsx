import { keepPreviousData, useQuery } from "@tanstack/react-query";
import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faFileCsv } from "@fortawesome/sharp-solid-svg-icons/faFileCsv";
import { faFileZipper } from "@fortawesome/sharp-solid-svg-icons/faFileZipper";
import { faRightLeft } from "@fortawesome/sharp-solid-svg-icons/faRightLeft";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useMemo } from "react";
import { useNavigate } from "react-router";

import { isAccess } from "~/access/model";
import { EmptyState } from "~/components/feedback";
import { notify } from "~/components/toast";
import { wordOf } from "~/files/kinds";
import { isDataFiles, isDump } from "~/files/model";
import { openFiles, useSetFiles } from "~/files/open";
import { Capability, type Connection } from "~/gen/dbselect/v1/connection_pb";
import { client, errorMessage } from "~/lib/api";
import { can } from "~/lib/engine";
import { catalogQuery } from "~/lib/session";
import { running } from "~/tools/lifecycle";
import { useWorkspace } from "~/workspace/context";
import { compareHref, compareTabId } from "~/workspace/store";
import { listSpecs, paired, pairsOf, scoped } from "./data-plan";
import { DataResults } from "./data-results";
import { sections } from "./data-run";
import { DataSetup } from "./data-setup";
import { dataCompare, placeOf, useDataState, type Sides } from "./data-store";
import { DataSynced } from "./data-synced";
import { comparePair, countPairs } from "./files";
import { CompareFrame, type Frame, Unpicked } from "./frame";
import type { FilePick } from "./sides";

/** useTables are the tables of a side whose files are picked by them. */
function useTables(connection: Connection | undefined, schema: string, on: boolean): string[] {
  const catalog = useQuery({ ...catalogQuery(connection?.id ?? "", false), enabled: on });
  const own = catalog.data?.schemas.find((s) => s.name === schema);
  return on ? (own?.relations.map((r) => r.name) ?? []) : [];
}

/**
 * DataView is a compare's data: the rows of the source's tables beside the target's, table by table, and the
 * rows checked written to the target. It compares two schemas of one engine or of two. Nothing is read of a
 * table's rows until the customer presses Compare, and everything of it is kept in memory alone, outside this
 * screen, so a compare or a sync goes on while another tab is shown.
 */
export function DataView({ frame }: { frame: Frame }) {
  const { connection } = useWorkspace();
  const navigate = useNavigate();
  const { comparison, source, picked, files } = frame;
  const { sourceSchema, targetSchema, table } = comparison;
  const store = useMemo(() => {
    const found = dataCompare(placeOf(connection.id, compareTabId(comparison), table));
    const { sourceTable } = comparison;
    // A pair outlives a reload in its address.
    if (table && sourceTable && !found.snapshot().narrowing[table]) {
      found.set({ narrowing: paired({}, table, sourceTable), folds: [table] });
    }
    return found;
  }, [connection.id, comparison, table]);
  const state = useDataState(store);
  const held = table === undefined ? undefined : state.narrowing[table];
  const pairedWith = held?.byHand ? held.source : undefined;
  useEffect(() => {
    if (pairedWith !== comparison.sourceTable) {
      const { sourceTable: _, ...rest } = comparison;
      void navigate(
        compareHref(connection.id, {
          ...rest,
          ...(pairedWith ? { sourceTable: pairedWith } : {}),
        }),
        { replace: true },
      );
    }
  }, [pairedWith, comparison, connection.id, navigate]);
  const { run, sync } = state;
  const sourceId = source?.id ?? "";
  const sides = useMemo<Sides>(
    () => ({
      source: { connectionId: sourceId, schema: sourceSchema },
      target: { connectionId: connection.id, schema: targetSchema },
    }),
    [sourceId, sourceSchema, connection.id, targetSchema],
  );
  const setFiles = useSetFiles();
  const sourceFiles = useTables(source, sourceSchema, files.source);
  const targetFiles = useTables(connection, targetSchema, files.target);
  // A file is never written, so no table is compared into one, and one connection's files are told apart first.
  const dumped = isDump(connection);
  const word = wordOf(connection);
  // Two tables of an Access database may be compared, once they are paired.
  const aimless =
    frame.same && (dumped || (isAccess(connection) && table !== undefined && !pairedWith));
  const backwards = picked && files.target && !files.source;
  const unpaired = frame.same && files.target && table === undefined;
  const specs = useMemo(() => listSpecs(state.narrowing), [state.narrowing]);
  // Listing reads both catalogs and no row. A pairing or a key changed lists again, and what was listed stays
  // drawn until it has.
  const listing = useQuery({
    queryKey: ["data-tables", sides, specs],
    queryFn: ({ signal }) => client.listDataTables({ ...sides, specs }, { signal }),
    enabled: picked && !aimless && !backwards && !unpaired,
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  });
  const tables = listing.data?.tables;
  const pairs = useMemo(
    () => pairsOf(scoped(tables ?? [], table), frame.same),
    [tables, table, frame.same],
  );
  // A name of another case is the target's own from here on, which its pair is kept under.
  const alike = listing.isPlaceholderData ? undefined : pairs[0]?.table.target;
  useEffect(() => {
    if (table !== undefined && alike && alike !== table) {
      void navigate(compareHref(connection.id, { ...comparison, table: alike }), { replace: true });
    }
  }, [table, alike, comparison, connection.id, navigate]);
  // Where the two engines are one, how two tables are built is compared in the other view.
  const structureHref =
    source?.engine === connection.engine && can(connection, Capability.SCHEMA_COMPARE)
      ? compareHref(connection.id, {
          ...comparison,
          view: undefined,
          table: undefined,
          sourceTable: undefined,
        })
      : undefined;
  const everyTable = () =>
    void navigate(
      compareHref(connection.id, { ...comparison, table: undefined, sourceTable: undefined }),
      {
        replace: true,
      },
    );

  const sourceFile =
    table === undefined ? "" : (state.narrowing[table]?.source ?? pairs[0]?.table.source ?? "");
  const pairUp = (target: string, from: string) =>
    void navigate(
      comparePair(
        { connectionId: connection.id, schema: targetSchema, table: target },
        { connectionId: sourceId, schema: sourceSchema, table: from },
      ),
      { replace: true },
    );
  // One file picked is paired with its namesake on the other side, or with the first that is not it.
  const beside = (name: string, among: string[]) =>
    (frame.same ? undefined : among.find((n) => n === name)) ??
    among.find((n) => !frame.same || n !== name) ??
    "";
  // A dump's side picks its schema, and the tables are paired in the list.
  const sourcePick: FilePick | undefined =
    files.source && source && isDataFiles(source)
      ? {
          files: files.target || table !== undefined ? sourceFiles : [],
          file: sourceFile,
          every: frame.same ? "Pick a file" : "Every file",
          // The other side's own file picked is the two of them swapped.
          onFile: (name) =>
            pairUp(
              frame.same && name === table
                ? sourceFile === name
                  ? beside(name, targetFiles)
                  : sourceFile
                : (table ?? beside(name, targetFiles)),
              name,
            ),
        }
      : undefined;
  const targetPick: FilePick | undefined =
    files.target && !backwards && !dumped
      ? {
          files: targetFiles,
          file: table ?? "",
          every: frame.same ? "Pick a file" : "Every file",
          onFile: (name) =>
            pairUp(
              name,
              frame.same && name === sourceFile
                ? table === undefined || table === name
                  ? beside(name, sourceFiles)
                  : table
                : sourceFile || beside(name, sourceFiles),
            ),
        }
      : undefined;
  const swapFiles =
    !aimless && files.source && files.target && table !== undefined && sourceFile !== ""
      ? () => {
          const href = comparePair(
            { connectionId: sourceId, schema: sourceSchema, table: sourceFile },
            { connectionId: connection.id, schema: targetSchema, table },
          );
          if (sourceId === connection.id) {
            void navigate(href, { replace: true });
            return;
          }
          frame.onPick({
            source: connection.id,
            sourceSchema: targetSchema,
            target: sourceId,
            targetSchema: sourceSchema,
            table: sourceFile,
            sourceTable: table,
          });
        }
      : undefined;

  const reopen = async () => {
    try {
      for (const side of new Set([source, connection])) {
        if (side && isDataFiles(side)) {
          await setFiles(side, side.files?.files ?? []);
        }
      }
      store.again();
    } catch (err) {
      notify(errorMessage(err), "danger", 6000);
    }
  };

  const stage = !picked
    ? "unpicked"
    : aimless
      ? "aimless"
      : backwards
        ? "backwards"
        : unpaired
          ? "unpaired"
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
      sourceFile={sourcePick}
      targetFile={targetPick}
      onSwap={swapFiles}
      facts={
        stage === "results" && run.phase === "done" ? (
          <>
            <span>
              {differ} of {countPairs(run.tables.length, files)}{" "}
              {differ === 1 ? "differs" : "differ"}
            </span>
            {run.readTime !== undefined && (
              <span>read at {new Date(run.readTime).toLocaleTimeString()}</span>
            )}
          </>
        ) : (
          stage === "setup" && tables && <span>{countPairs(pairs.length, files)}</span>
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
          connection or of any other open one, of this engine or another, or an open file.
        </Unpicked>
      ) : stage === "aimless" ? (
        <div className="pane-state">
          <EmptyState icon={faFileZipper} title={`Pick what the ${word} is compared with`}>
            {dumped ? (
              <>
                Pick an open connection to a database, and its schema, as the target above: its rows
                can then be brought back from the {word}.{" "}
                {word === "dump" &&
                  "Or pick open data files, or another dump, on either side, to see what differs. "}
                A {word} is never written.
              </>
            ) : (
              <>
                Pick an open connection to a database, and its schema, as the target above: its rows
                can then be brought back from the file. Or pick open data files, a dump, or another
                Access database as the source, to see what differs. An Access database is never
                written.
              </>
            )}
          </EmptyState>
        </div>
      ) : stage === "backwards" ? (
        <div className="pane-state">
          <EmptyState
            icon={faFileCsv}
            title="A file is never written"
            actions={
              <wa-button
                appearance="outlined"
                onClick={() =>
                  frame.onPick({
                    source: connection.id,
                    sourceSchema: targetSchema,
                    target: sourceId,
                    targetSchema: sourceSchema,
                  })
                }
              >
                <span slot="start">
                  <FontAwesomeIcon icon={faRightLeft} />
                </span>
                Swap the sides
              </wa-button>
            }
          >
            The target is what a sync changes, and dbSelect only reads a file. With the sides
            swapped, the file is compared with the table
            {source && isAccess(source) ? "." : ", and the table can be synced from it."}
          </EmptyState>
        </div>
      ) : stage === "unpaired" ? (
        <div className="pane-state">
          <EmptyState
            icon={faFileCsv}
            title={targetFiles.length > 1 ? "Pick the two files" : "One file is open"}
            actions={
              targetFiles.length === 1 && (
                <wa-button appearance="outlined" onClick={openFiles}>
                  Add files
                </wa-button>
              )
            }
          >
            {targetFiles.length > 1
              ? "Pick the source's file and the target's above. Neither is read until you press Compare, and neither is ever written."
              : "Add the file to compare it with, or pick a database as the target above to compare the file with a table."}
          </EmptyState>
        </div>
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
          onReopen={
            [source, connection].some((side) => side && isDataFiles(side))
              ? () => void reopen()
              : undefined
          }
        />
      )}
    </CompareFrame>
  );
}
