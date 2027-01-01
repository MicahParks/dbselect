import { type ReactNode, type RefObject, useCallback, useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router";

import type { ToolbarItem } from "~/components/toolbar";
import type { SqlEditorHandle } from "~/editor/sql-editor";
import type { LargeReads } from "~/gen/dbselect/v1/across_pb";
import { useNarrow } from "~/lib/narrow";
import { codePointIndex } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import type { QueryRun, RunOptions } from "~/workspace/runs";
import { type QueryTab, tabHref } from "~/workspace/store";
import { acrossIcon } from "./commands";
import { ACROSS, isAcross } from "./model";
import { useOpenAcross, useSources, useStamp } from "./open";
import { type Asked, PlanPanel, usePlan, usePlanOpen } from "./plan";
import { ClosedNotice, goingOf, LargeQuestion } from "./run";
import { Teach } from "./teach";
import { useWritten } from "./written";

/** The editor's width in rem from which the plan stands beside it. */
const BESIDE_FROM = 58;

/** How long the text and the cursor rest before their plan is asked for, in milliseconds. */
const RESTS = 350;

/** Again runs what was refused once more, with what the customer agreed to since. */
type Again = (more: RunOptions) => void;

/** Across is what a query tab adds where its connection is the query across connections. */
export interface Across {
  on: boolean;
  /** watch goes on the editor's frame: the plan follows the cursor. */
  watch: {
    ref?: RefObject<HTMLDivElement | null>;
    onKeyUp?: () => void;
    onMouseUp?: () => void;
    "data-plan"?: "beside" | "under";
  };
  /** panel is the plan, under the editor. */
  panel: ReactNode;
  /** refused takes a run that was refused for a large read or a closed connection, and is false for any other. */
  refused: (done: QueryRun, again: Again) => boolean;
  /** forget drops what the last refusal left on screen. */
  forget: () => void;
  /** notice stands over the results. */
  notice: ReactNode;
  /** empty is what the results show before the first run. */
  empty: ReactNode;
  /** going is what the bar says while a run lasts. */
  going: (run: QueryRun | undefined) => ReactNode;
  /** tool is the way to the query across connections, under More, on every other connection. */
  tool: ToolbarItem[];
  dialog: ReactNode;
}

const off: Across = {
  on: false,
  watch: {},
  panel: null,
  refused: () => false,
  forget: () => {},
  notice: null,
  empty: undefined,
  going: () => undefined,
  tool: [],
  dialog: null,
};

/**
 * useAcross is the part of a query tab that belongs to a query across connections: the plan of the statement at
 * the cursor, the question before a large table is read, the offer to open a connection the statement names,
 * and what the results teach before the first run. Every part is nothing on any other connection.
 */
export function useAcross(tab: QueryTab, editor: RefObject<SqlEditorHandle | null>): Across {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const on = isAcross(connection);
  const sources = useSources(on).data ?? [];
  const stamp = useStamp();
  const [asked, setAsked] = useState<Asked>();
  const text = useRef(tab.sql);
  text.current = tab.sql;
  const timer = useRef<number>(undefined);
  const planned = usePlan(connection.id, on ? asked : undefined, stamp);
  // The statement the plan is of: a cursor that moves within it asks for nothing.
  const within = useRef<{ sql: string; from: number; to: number }>(undefined);
  if (planned.plan && asked && !planned.stale) {
    within.current = {
      sql: asked.sql,
      from: planned.plan.offset,
      to: planned.plan.offset + planned.plan.length,
    };
  }
  const look = useCallback(() => {
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => {
      const handle = editor.current;
      if (!handle) {
        return;
      }
      const selected = handle.selection();
      if (selected.trim() !== "") {
        setAsked((now) =>
          now?.sql === selected && now.cursor === undefined ? now : { sql: selected },
        );
        return;
      }
      const sql = text.current;
      const cursor = codePointIndex(sql, handle.cursor());
      const same = within.current;
      setAsked((now) => {
        if (now?.sql === sql && now.cursor !== undefined) {
          const inside = same?.sql === sql && cursor >= same.from && cursor <= same.to;
          if (
            now.cursor === cursor ||
            (inside && now.cursor >= same.from && now.cursor <= same.to)
          ) {
            return now;
          }
        }
        return { sql, cursor };
      });
    }, RESTS);
  }, [editor]);
  useEffect(() => {
    if (on) {
      look();
    }
    return () => window.clearTimeout(timer.current);
  }, [on, look, tab.sql]);

  useWritten((name) => {
    if (on) {
      editor.current?.insert(name);
    }
  });

  // The plan stands beside a wide editor, and under a narrow one.
  const frame = useRef<HTMLDivElement>(null);
  const narrow = useNarrow(frame, BESIDE_FROM);
  const [open, turn] = usePlanOpen();
  const [large, setLarge] = useState<{ asks: LargeReads; again: Again }>();
  // The refusal is of the text it was run with: once that changes, its offer would run another statement.
  const [closed, setClosed] = useState<{ names: string[]; again: Again; sql: string }>();

  const { open: openAcross } = useOpenAcross();
  if (!on) {
    return {
      ...off,
      tool: [
        {
          id: "across",
          label: ACROSS,
          icon: acrossIcon,
          place: "more",
          why: "join tables of several connections in one statement",
          onSelect: () => openAcross(),
        },
      ],
    };
  }
  const blank = tab.sql.trim() === "";
  // What is written already stays: the example then opens in a tab of its own.
  const write = (sql: string) => {
    if (blank) {
      editor.current?.setValue(sql);
      editor.current?.focus();
    } else {
      void navigate(tabHref(connection.id, store.newQueryTab(sql)));
    }
  };
  return {
    on,
    watch: {
      ref: frame,
      onKeyUp: look,
      onMouseUp: look,
      "data-plan": open && !blank && !narrow ? "beside" : "under",
    },
    panel: (
      <PlanPanel
        planned={planned}
        sources={sources}
        blank={blank}
        open={open}
        onTurn={turn}
        onOpened={look}
      />
    ),
    refused(done, again) {
      if (done.large) {
        setLarge({ asks: done.large, again });
        return true;
      }
      if (done.closed) {
        setClosed({ names: done.closed, again, sql: tab.sql });
        return true;
      }
      return false;
    },
    forget() {
      setClosed(undefined);
    },
    notice: closed?.sql === tab.sql && (
      <ClosedNotice
        names={closed.names}
        onOpened={() => closed.again({})}
        onDismiss={() => setClosed(undefined)}
      />
    ),
    empty: <Teach onWrite={write} />,
    going: goingOf,
    tool: [],
    dialog: (
      <LargeQuestion
        asks={large?.asks}
        onRun={() => {
          const again = large?.again;
          setLarge(undefined);
          again?.({ largeReads: true });
        }}
        onCancel={() => setLarge(undefined)}
      />
    ),
  };
}
