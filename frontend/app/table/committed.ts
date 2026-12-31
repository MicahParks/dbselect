import { useSyncExternalStore } from "react";

import type { CommitUndo } from "~/gen/dbselect/v1/dbselect_service_pb";
import { listenerSet } from "~/lib/listeners";
import { countOf } from "~/lib/text";

/** Left is a row an undo leaves as it is: what names it, and why, as the end of a sentence about it. */
export interface Left {
  label: string;
  why: string;
}

/** Committed is a commit of a table's rows. Its old values stay with the server: this is what the screen says of it. */
export interface Committed {
  /** undoId names the commit to the server: empty where nothing of it can be put back, for the reason in why. */
  undoId: string;
  why: string;
  at: Date;
  count: number;
  /** parts says what the changes were, and rows what a cascade took with them. */
  parts: string;
  rows: string;
  missing: Left[];
  triggers: boolean;
  /** dropped is how many earlier commits can no longer be undone, their old values let go to hold this one's. */
  dropped: number;
}

/** Staged is an undo whose changes are pending: how many of the commit's, and the rows left out. */
export interface Staged {
  undoId: string;
  at: Date;
  count: number;
  of: number;
  left: Left[];
}

export function committedLabel(count: number): string {
  return `Committed ${countOf(count, "change")}`;
}

/** choiceLabel names one of several commits that can be undone. */
export function choiceLabel(commit: Committed): string {
  return `${timeOf(commit.at)} · ${countOf(commit.count, "change")}`;
}

/** timeOf is a commit's time of day, with its date where that is not today. */
export function timeOf(at: Date, now = new Date()): string {
  const time = at.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  return at.toDateString() === now.toDateString() ? time : `${at.toLocaleDateString()} ${time}`;
}

const NONE: readonly Committed[] = [];

/** CommittedStore holds what one connection's commits were, by table, for as long as the server can undo them. */
export class CommittedStore {
  private tables = new Map<string, readonly Committed[]>();
  private shown = new Map<string, Committed>();
  private staged = new Map<string, Staged>();
  private listeners = listenerSet();

  subscribe = this.listeners.subscribe;

  /** undoable are a table's commits that can be undone, the newest first. */
  undoable(table: string): readonly Committed[] {
    return this.tables.get(table) ?? NONE;
  }

  /** last is the table's newest commit until it is dismissed. */
  last(table: string): Committed | undefined {
    return this.shown.get(table);
  }

  stagedUndo(table: string): Staged | undefined {
    return this.staged.get(table);
  }

  /**
   * add keeps a commit in place of the table's last one. used are the commits it put rows of back: any other that the
   * server let go of can no longer be undone, which the commit says.
   */
  add(
    table: string,
    undo: CommitUndo,
    commit: Pick<Committed, "at" | "count" | "parts" | "rows">,
    used: ReadonlySet<string>,
  ) {
    const gone = new Set(undo.dropped);
    for (const [name, commits] of this.tables) {
      this.tables.set(
        name,
        commits.filter((c) => !gone.has(c.undoId)),
      );
    }
    for (const [name, commit] of this.shown) {
      if (gone.has(commit.undoId)) {
        this.shown.delete(name);
      }
    }
    const added: Committed = {
      ...commit,
      undoId: undo.undoId,
      why: undo.why,
      missing: undo.missing.map(({ label, why }) => ({ label, why })),
      triggers: undo.triggers,
      dropped: undo.dropped.filter((id) => !used.has(id)).length,
    };
    if (added.undoId !== "") {
      this.tables.set(table, [added, ...this.undoable(table)]);
    }
    this.shown.set(table, added);
    this.staged.delete(table);
    this.listeners.notify();
  }

  dismiss(table: string) {
    this.shown.delete(table);
    this.listeners.notify();
  }

  stage(table: string, staged: Staged) {
    this.staged.set(table, staged);
    this.listeners.notify();
  }
}

export function useCommitted(store: CommittedStore, table: string) {
  return {
    undoable: useSyncExternalStore(store.subscribe, () => store.undoable(table)),
    last: useSyncExternalStore(store.subscribe, () => store.last(table)),
    staged: useSyncExternalStore(store.subscribe, () => store.stagedUndo(table)),
  };
}
