import { keepPreviousData, useQuery } from "@tanstack/react-query";
import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faFileCsv } from "@fortawesome/sharp-solid-svg-icons/faFileCsv";
import { faFileZipper } from "@fortawesome/sharp-solid-svg-icons/faFileZipper";
import { faRightLeft } from "@fortawesome/sharp-solid-svg-icons/faRightLeft";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMemo } from "react";
import { useNavigate } from "react-router";

import { EmptyState } from "~/components/feedback";
import { notify } from "~/components/toast";
import { isDataFiles, isDump } from "~/files/model";
import { openFiles, useSetFiles } from "~/files/open";
import { Capability, type Connection } from "~/gen/dbselect/v1/connection_pb";
import { client, errorMessage } from "~/lib/api";
import { can } from "~/lib/engine";
import { catalogQuery } from "~/lib/session";
import { running } from "~/tools/lifecycle";
import { useWorkspace } from "~/workspace/context";
import { compareHref, compareTabId } from "~/workspace/store";
import { listSpecs, pairsOf, scoped } from "./data-plan";
import { DataResults } from "./data-results";
import { sections } from "./data-run";
import { DataSetup } from "./data-setup";
import { dataCompare, placeOf, useDataState, type Sides } from "./data-store";
import { DataSynced } from "./data-synced";
import { comparePair, countPairs } from "./files";
import { CompareFrame, type Frame, Unpicked } from "./frame";
import type { FilePick } from "./sides";

/** useFiles are the files of a connection that is of files, by their tables' names. */
function useFiles(connection: Connection | undefined, on: boolean): string[] {
  const catalog = useQuery({ ...catalogQuery(connection?.id ?? "", false), enabled: on });
  return on ? (catalog.data?.schemas.flatMap((s) => s.relations.map((r) => r.name)) ?? []) : [];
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
  const setFiles = useSetFiles();
  const sourceFiles = useFiles(source, files.source);
  const targetFiles = useFiles(connection, files.target);
  // A file is never written, so no table is compared into one, and one connection's files are told apart first.
  const dumped = isDump(connection);
  const aimless = dumped && source?.id === connection.id;
  const backwards = picked && !aimless && (dumped || (files.target && !files.source));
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
  // Where the two engines are one, how two tables are built is compared in the other view.
  const structureHref =
    source?.engine === connection.engine && can(connection, Capability.SCHEMA_COMPARE)
      ? compareHref(connection.id, { ...comparison, view: undefined, table: undefined })
      : undefined;
  const everyTable = () =>
    void navigate(compareHref(connection.id, { ...comparison, table: undefined }), {
      replace: true,
    });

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
  const sourcePick: FilePick | undefined = files.source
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
    files.target && !backwards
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
    files.source && files.target && table !== undefined && sourceFile !== ""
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
          connection or of any other open one, of this engine or another, or an open CSV file.
        </Unpicked>
      ) : stage === "aimless" ? (
        <div className="pane-state">
          <EmptyState icon={faFileZipper} title="Pick what the dump is compared with">
            A dump is never written, so it is the source. Pick an open connection to a database, and
            its schema, as the target above. Its rows can then be brought back from the dump.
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
            swapped, the file is compared with the table, and the table can be synced from it.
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
          onReopen={files.source ? () => void reopen() : undefined}
        />
      )}
    </CompareFrame>
  );
}
