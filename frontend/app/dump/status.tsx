import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/progress-bar/progress-bar.js";
import { faCircleQuestion } from "@fortawesome/sharp-solid-svg-icons/faCircleQuestion";
import { faFileZipper } from "@fortawesome/sharp-solid-svg-icons/faFileZipper";
import { faPause } from "@fortawesome/sharp-solid-svg-icons/faPause";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faShareFromSquare } from "@fortawesome/sharp-solid-svg-icons/faShareFromSquare";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { doubtful } from "~/backup/words";
import { wordOf } from "~/files/kinds";
import { type Command, useCommands } from "~/components/palette";
import { isDump } from "~/files/model";
import { DumpState } from "~/gen/dbselect/v1/dump_pb";
import { queryClient } from "~/lib/api";
import { invalidateCatalog } from "~/lib/session";
import { countOf, formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { dumpHref } from "~/workspace/store";
import {
  bareName,
  countOfItems,
  foundSoFar,
  isBroken,
  isUnsettled,
  nameOf,
  percentOf,
  readOf,
  standingOf,
  tableOf,
  useDump,
} from "./model";
import { useDumpActions } from "./reading";

/** Focus is the part of This dump a way there leads to: its head, or one of its sections. */
export type Focus = "head" | "passed-over" | "not-understood";

/** useShowDump shows This dump, and puts the keyboard on a part of it. */
function useShowDump(): (focus?: Focus) => void {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  return (focus = "head") => {
    store.openDump();
    void navigate(dumpHref(connection.id), { state: { focus } });
  };
}

/** DumpChips are what is true of a dump in the top bar, the one most needed first: a narrow bar keeps that alone. */
export function DumpChips() {
  const { connection } = useWorkspace();
  const dump = useDump(connection);
  const show = useShowDump();
  if (!isDump(connection)) {
    return null;
  }
  return (
    <>
      {dump && isBroken(dump) && (
        <button
          type="button"
          className="chip chip-danger chip-button dump-chip"
          onClick={() => show()}
        >
          <FontAwesomeIcon icon={faTriangleExclamation} /> cut short
        </button>
      )}
      {dump && !isBroken(dump) && doubtful(dump).length > 0 && (
        <button
          type="button"
          className="chip chip-warning chip-button dump-chip"
          onClick={() => show()}
        >
          <FontAwesomeIcon icon={faTriangleExclamation} /> written to meanwhile
        </button>
      )}
      {dump && isUnsettled(dump) && (
        <button type="button" className="chip chip-button dump-chip" onClick={() => show()}>
          {dump.state === DumpState.READING ? (
            <>
              <span className="live-dot" aria-hidden="true"></span> reading {percentOf(dump)}%
            </>
          ) : (
            <>
              <FontAwesomeIcon icon={faPause} /> stopped at {percentOf(dump)}%
            </>
          )}
        </button>
      )}
      <button type="button" className="chip chip-button dump-chip" onClick={() => show()}>
        <FontAwesomeIcon icon={faFileZipper} /> {wordOf(connection)} file
      </button>
    </>
  );
}

/** DumpReadItem is the read through a dump in the status bar: how far it is, and what stops it and goes on. */
export function DumpReadItem() {
  const { connection } = useWorkspace();
  const dump = useDump(connection);
  const { setReading, setting } = useDumpActions(connection);
  if (!dump) {
    return null;
  }
  const reading = dump.state === DumpState.READING;
  return (
    <>
      <span className="wa-visually-hidden" role="status">
        <End />
      </span>
      {isUnsettled(dump) && dump.changed === "" && (
        <span className="statusbar-item dump-read">
          {reading ? (
            <>
              <wa-progress-bar
                label={`Reading ${nameOf(dump)}`}
                value={percentOf(dump)}
              ></wa-progress-bar>
              <span className="dump-read-words truncate">
                <span className="dump-read-long">Reading · </span>
                {percentOf(dump)}%
                <span className="dump-read-longest">
                  {" "}
                  · {readOf(dump)}
                  {dump.reading !== "" && (
                    <>
                      {" "}
                      · in <span className="mono">{bareName(dump.reading)}</span>
                    </>
                  )}
                </span>
              </span>
            </>
          ) : (
            <span className="dump-read-words truncate">
              <span className="dump-read-long">Stopped at </span>
              {percentOf(dump)}%
            </span>
          )}
          <button
            type="button"
            className="dump-read-action"
            disabled={setting}
            onClick={() => setReading(!reading)}
          >
            {reading ? (
              <>
                Stop<span className="dump-read-long"> reading</span>
              </>
            ) : (
              "Read the rest"
            )}
          </button>
        </span>
      )}
    </>
  );
}

/** End says once how a read ended, for one that ended while its workspace was shown. */
function End() {
  const { connection } = useWorkspace();
  const dump = useDump(connection);
  const [said, setSaid] = useState("");
  const wasReading = useRef(false);
  const reading = dump?.state === DumpState.READING;
  useEffect(() => {
    if (dump && wasReading.current && !isUnsettled(dump)) {
      const ends =
        dump.state === DumpState.WHOLE
          ? "It is whole."
          : isBroken(dump)
            ? "It is cut short."
            : "Its end is not marked.";
      setSaid(`${nameOf(dump)} is read: ${countOf(dump.tables.length, "table")}. ${ends}`);
    }
    wasReading.current = reading;
  }, [dump, reading]);
  return said;
}

/** DumpHead is the catalog's first line for a dump: the way to This dump, and how many of its tables are read. */
export function DumpHead() {
  const { connection } = useWorkspace();
  const dump = useDump(connection);
  const show = useShowDump();
  if (!dump) {
    return null;
  }
  const read = dump.tables.filter(
    (t) => !["reading", "stopped", "unreached"].includes(standingOf(dump, t)),
  );
  return (
    <button type="button" className="catalog-dump" onClick={() => show()}>
      <FontAwesomeIcon icon={faFileZipper} fixedWidth />
      <span>This {wordOf(dump)}</span>
      <span className="catalog-count">
        {isUnsettled(dump)
          ? `${formatCount(read.length)} of ${foundSoFar(dump, dump.tables.length)} tables read`
          : countOf(dump.tables.length, "table")}
      </span>
    </button>
  );
}

/** NotUnderstoodCount marks This dump's tab with how much of the dump was not understood. */
export function NotUnderstoodCount() {
  const { connection } = useWorkspace();
  const dump = useDump(connection);
  const count = dump ? countOfItems(dump.notUnderstood) : 0n;
  return count === 0n ? null : (
    <span className="tab-count">
      {formatCount(count)}
      <span className="wa-visually-hidden"> not understood</span>
    </span>
  );
}

/** DumpMark marks a dump's table in the catalog where its rows are not all there. */
export function DumpMark({ schema, name }: { schema: string; name: string }) {
  const { connection } = useWorkspace();
  const dump = useDump(connection);
  const table = dump && tableOf(dump, schema, name);
  switch (table && standingOf(dump!, table)) {
    case "reading":
      return (
        <span className="catalog-count dump-mark">
          <span className="live-dot" aria-hidden="true"></span> reading
        </span>
      );
    case "stopped":
      return (
        <span
          className="chip chip-warning dump-mark"
          title={`Read to row ${formatCount(table!.rows)}`}
        >
          stopped
        </span>
      );
    case "unreached":
      return <span className="chip chip-quiet dump-mark">not reached</span>;
    case "cut":
    case "missing":
      return <span className="chip chip-danger dump-mark">cut short</span>;
    case "refused":
      return (
        <span className="chip chip-quiet dump-mark" title={table!.error}>
          not read
        </span>
      );
  }
  return table && table.doubt !== "" ? (
    <span className="chip chip-warning dump-mark" title={table.doubt}>
      written to
    </span>
  ) : null;
}

/** DumpWatch keeps a workspace's catalog up with the read through its dump, and offers the dump's actions. */
export function DumpWatch() {
  const { connection } = useWorkspace();
  const dump = useDump(connection);
  const show = useShowDump();
  const { setReading } = useDumpActions(connection);
  const met =
    dump && [dump.tables.length, dump.views, dump.routines, dump.sequences, dump.indexes].join();
  const settled = dump !== undefined && !isUnsettled(dump);
  useEffect(() => {
    if (settled) {
      void invalidateCatalog(connection.id);
    } else if (met !== undefined) {
      void queryClient.invalidateQueries({ queryKey: ["catalog", connection.id] });
    }
  }, [met, settled, connection.id]);

  useCommands((): Command[] => {
    if (!dump) {
      return [];
    }
    const word = wordOf(dump);
    const group = `This ${word}`;
    const detail = nameOf(dump);
    return [
      {
        id: "dump:show",
        group,
        label: `Show this ${word}`,
        detail,
        icon: faFileZipper,
        keywords: "file made by whole cut",
        run: () => show(),
      },
      ...(dump.state === DumpState.READING
        ? [
            {
              id: "dump:stop",
              group,
              label: "Stop reading",
              detail,
              icon: faPause,
              keywords: "pause cancel",
              run: () => setReading(false),
            },
          ]
        : []),
      ...(dump.state === DumpState.STOPPED
        ? [
            {
              id: "dump:rest",
              group,
              label: "Read the rest",
              detail,
              icon: faPlay,
              keywords: "go on continue resume",
              run: () => setReading(true),
            },
          ]
        : []),
      // A backup has no statements to understand or pass over.
      ...(word === "backup" ? [] : notes()),
    ];
    function notes(): Command[] {
      return [
        {
          id: "dump:not-understood",
          group,
          label: "Show what was not understood",
          detail,
          icon: faCircleQuestion,
          keywords: "statements types skipped problems",
          run: () => show("not-understood"),
        },
        {
          id: "dump:passed-over",
          group,
          label: "Show what was passed over",
          detail,
          icon: faShareFromSquare,
          keywords: "skipped grants settings comments secrets",
          run: () => show("passed-over"),
        },
      ];
    }
  });
  return null;
}
