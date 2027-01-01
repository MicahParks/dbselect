import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faEquals } from "@fortawesome/sharp-solid-svg-icons/faEquals";
import { faTableList } from "@fortawesome/sharp-solid-svg-icons/faTableList";
import { faTableRows } from "@fortawesome/sharp-solid-svg-icons/faTableRows";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { client } from "~/lib/api";
import { can, engineName } from "~/lib/engine";
import { label } from "~/lib/session";
import { countOf } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { Differences } from "./differences";
import {
  FileNotes,
  FileProblem,
  leavesOut,
  NotInFile,
  SnapshotFacts,
  SnapshotNotes,
  snapshotSays,
} from "./file-notes";
import { CompareFrame, type Frame, Unpicked } from "./frame";
import { byHand } from "./model";
import { RoutineNotes } from "./routine-notes";

const ROUTINES = "function, and procedure";

/**
 * StructureView is a compare's structure: what the target schema lacks or has otherwise than the source, each
 * difference with a box, and the statements that bring the target to the source. It compares two schemas of one
 * engine, since those statements are that engine's SQL: two engines are sent on to their data.
 */
export function StructureView({ frame }: { frame: Frame }) {
  const { connection } = useWorkspace();
  const { source, file, sourceName, targetName, picked, same } = frame;
  const { sourceSchema, targetSchema } = frame.comparison;
  const twoEngines = source !== undefined && source.engine !== connection.engine;
  const compare = useQuery({
    queryKey: [
      "compare",
      file ? [file.kind.format, file.path, file.schema] : source?.id,
      sourceSchema,
      connection.id,
      targetSchema,
    ],
    queryFn: ({ signal }) =>
      client.compareSchemas(
        {
          source: !file
            ? { case: "live", value: { connectionId: source?.id, schema: sourceSchema } }
            : file.kind.format === "snapshot"
              ? { case: "snapshot", value: { path: file.path } }
              : { case: "dbml", value: { path: file.path, schema: file.schema } },
          target: { connectionId: connection.id, schema: targetSchema },
        },
        { signal },
      ),
    enabled: picked && !same && !twoEngines,
    // A compare is what the two schemas were when they were read, and its statements are written from that: a
    // tab come back to after a minute reads them again, and the head says when they were read.
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  });
  const report = compare.data?.file;
  const problem = report?.problem;
  const differences = problem ? undefined : compare.data?.differences;
  const uncompared = compare.data?.uncompared ?? [];
  const engine = engineName(connection.engine);
  const again = () => void compare.refetch();
  const notes = report?.snapshot ? (
    <SnapshotNotes
      report={report}
      targetName={targetName}
      targetVersion={connection.serverVersion}
    />
  ) : (
    file &&
    report && <FileNotes file={file} report={report} targetName={targetName} engine={engine} />
  );

  useCommands((): Command[] => [
    ...(compare.isEnabled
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
        ]
      : []),
  ]);

  const made = differences ? byHand(differences) : 0;
  return (
    <CompareFrame
      frame={frame}
      busy={compare.isFetching}
      fileSchemas={
        report && !problem && !report.snapshot
          ? { schemas: report.schemas, schema: report.schema }
          : undefined
      }
      facts={
        <>
          {differences && differences.length > 0 && (
            <span>{countOf(differences.length, "difference")}</span>
          )}
          {made > 0 && <span>{made} made by hand</span>}
          {report?.snapshot && <SnapshotFacts head={report.snapshot} />}
          {differences && (
            <span>
              {file ? "file read" : "read at"}{" "}
              {new Date(compare.dataUpdatedAt).toLocaleTimeString()}
            </span>
          )}
        </>
      }
    >
      {(ask) =>
        twoEngines ? (
          <div className="pane-state">
            <EmptyState
              icon={faTableList}
              title="Structure is compared within one engine"
              actions={
                can(connection, Capability.DATA_COMPARE) && (
                  <wa-button variant="brand" onClick={() => frame.onView("data")}>
                    <span slot="start">
                      <FontAwesomeIcon icon={faTableRows} />
                    </span>
                    Compare the data
                  </wa-button>
                )
              }
            >
              {label(source)} is {engineName(source.engine)} and {label(connection)} is{" "}
              {engineName(connection.engine)}. dbSelect writes the statements that change a schema
              in its engine's own SQL, so it compares the structure of two schemas of one engine.
              The rows of two engines it does compare.
            </EmptyState>
          </div>
        ) : !picked ? (
          <Unpicked frame={frame}>
            dbSelect lists what {targetSchema === "" ? "the target" : <b>{targetSchema}</b>} lacks
            or has otherwise than the source, and writes the statements that bring it to the source:
            nothing runs until you say so. The source is a schema of this connection or of any other
            open {engineName(connection.engine)} connection, or a file: a schema snapshot, or DBML.
          </Unpicked>
        ) : same ? (
          <div className="pane-state">
            <EmptyState icon={faEquals} title="The source and the target are one schema">
              Pick another schema on either side: a schema has no difference from itself.
            </EmptyState>
          </div>
        ) : compare.isPending ? (
          <div className="pane-state compare-reading">
            <Busy>
              Reading {sourceName}
              {file ? "" : ` and ${targetName}`}…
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
        ) : file && problem ? (
          <div className="pane-state">
            <FileProblem
              file={file}
              problem={problem}
              reading={compare.isFetching}
              onAgain={again}
              onChoose={() => ask(file.kind)}
            />
          </div>
        ) : file && report && differences?.length === 0 ? (
          <div className="pane-scroll compare-scroll">
            {(snapshotSays(report) || report.leftOut.length + report.notes.length > 0) && notes}
            <RoutineNotes uncompared={uncompared} differences={[]} />
            <EmptyState
              icon={file.kind.whole ? faCircleCheck : faEquals}
              title={
                file.kind.whole
                  ? `${targetName} matches the snapshot`
                  : `${targetName} has everything the file says`
              }
              actions={
                <wa-button appearance="outlined" loading={compare.isFetching} onClick={again}>
                  <span slot="start">
                    <FontAwesomeIcon icon={faArrowsRotate} />
                  </span>
                  Compare again
                </wa-button>
              }
            >
              {file.kind.whole
                ? `Every table, view, sequence, ${ROUTINES} is as the file holds it. The tables' columns, keys, checks, indexes, triggers, and comments are the same too.`
                : report.leftOut.length + report.notes.length === 0 && (
                    <NotInFile report={report} targetName={targetName} />
                  )}
            </EmptyState>
          </div>
        ) : differences === undefined || differences.length === 0 ? (
          <div className={uncompared.length > 0 ? "pane-scroll compare-scroll" : "pane-state"}>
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
              {targetName} has every table, view, sequence, {ROUTINES} of {sourceName}, and nothing
              more. The tables' columns, keys, checks, indexes, triggers, and comments are the same
              too.
            </EmptyState>
          </div>
        ) : (
          <Differences
            differences={differences}
            uncompared={uncompared}
            targetName={targetName}
            targetSchema={targetSchema}
            comparing={compare.isFetching}
            onCompare={() => compare.refetch()}
            source={source && { connectionId: source.id, schema: sourceSchema }}
            side={
              source
                ? {
                    side: {
                      case: "live",
                      value: { connectionId: source.id, schema: sourceSchema },
                    },
                  }
                : file?.kind.format === "snapshot"
                  ? { side: { case: "snapshot", value: { path: file.path } } }
                  : undefined
            }
            fromFile={
              file && report
                ? {
                    name: file.name,
                    lead: notes,
                    leaves: leavesOut(report, engine),
                    whole: file.kind.whole,
                  }
                : undefined
            }
          />
        )
      }
    </CompareFrame>
  );
}
