import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";

import type { Chart } from "~/gen/dbselect/v1/chart_pb";
import type { FolderFile } from "~/gen/dbselect/v1/folder_pb";
import { chartRunQuery } from "./charts";
import { rememberRan, useRanFiles, waits } from "./folder";

/** Held is what a page was opened on, while a file on disk may already say something else. */
export interface Held<T> {
  /** held is what the page is drawn from. */
  held: T;
  /** changed is a file that changed on disk while the page was edited. */
  changed: boolean;
  /** onEdited is told whether the page holds edits that are not saved. */
  onEdited: (edited: boolean) => void;
  /** keep goes on with the page's edits over what is on disk now, and take lets them go for it. */
  keep: () => void;
  take: () => void;
}

/**
 * useHeld follows what the server has of a chart or a dashboard, until the page is edited: then a file that changes on
 * disk is told of and does not take the edits away. key is what tells two contents apart.
 */
export function useHeld<T extends { id: string; file?: FolderFile }>(
  now: T,
  key: (item: T) => string,
): Held<T> {
  const [held, setHeld] = useState(now);
  const [edited, setEdited] = useState(false);
  const same = key(held) === key(now);
  if (held !== now && (!now.file || !edited || same)) {
    setHeld(now);
  }
  return {
    held,
    changed: edited && !same && now.file !== undefined && held.file?.revision !== now.file.revision,
    onEdited: setEdited,
    keep: () => setHeld({ ...held, file: now.file }),
    take: () => {
      setEdited(false);
      setHeld(now);
    },
  };
}

const NONE = { id: "", sql: "" };

/**
 * useChartRun is a chart's run on an open connection. A file's chart whose statement is not the one last run here
 * waits for run to be called: a pull never runs anything by itself. freshWaits holds one never run here too.
 */
export function useChartRun(
  chart: Chart | null | undefined,
  connectionId: string,
  {
    enabled,
    freshWaits = false,
    refetchInterval = false,
  }: { enabled: boolean; freshWaits?: boolean; refetchInterval?: number | false },
) {
  useRanFiles();
  const waiting = !!chart && waits(chart, freshWaits);
  const on = enabled && !!chart && !waiting;
  const run = useQuery({
    ...chartRunQuery(chart ?? NONE, connectionId),
    enabled: on,
    refetchInterval,
  });
  useEffect(() => {
    if (on && chart) {
      rememberRan(chart);
    }
  }, [on, chart]);
  return {
    run,
    waiting,
    /** start runs the statement: it is then the one last run here. */
    start: () => {
      if (waiting && chart) {
        rememberRan(chart);
      } else {
        void run.refetch();
      }
    },
  };
}
