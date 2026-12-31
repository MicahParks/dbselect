import { useSyncExternalStore } from "react";

import { searching, untilRead } from "~/files/until-read";
import { type Dump, DumpState, type DumpTable } from "~/gen/dbselect/v1/dump_pb";
import { client, errorMessage, queryClient } from "~/lib/api";
import { listenerSet } from "~/lib/listeners";
import { barren, dumpQuery, isBroken, partialWhy } from "./model";

/** FoundIn is how many rows of a table hold what was searched for, or why they were not counted. */
interface FoundIn {
  schema: string;
  name: string;
  rows: number;
  error: string;
}

export interface SearchState {
  /** text is what was searched for last, empty before the first search. */
  text: string;
  running: boolean;
  /** cancelled is a search given up before it came to every table. */
  cancelled: boolean;
  /** asked is the table being searched, empty while the read is waited for to come to another. */
  asked: string;
  tables: FoundIn[];
}

const PAUSE_MS = 500;

/** CUT_SHORT is why a table a dump breaks off in or before is not searched: a part of it would answer for all. */
const CUT_SHORT = "the dump is cut short";
const STOPPED = "reading was stopped";

const idOf = (t: Pick<DumpTable, "schema" | "name">) => JSON.stringify([t.schema, t.name]);

/**
 * DumpSearch looks for a text in every table of a dump, one after another in the file's order. It goes on while other
 * tabs are shown, and what it found stays until the next search.
 */
class DumpSearch {
  private state: SearchState = {
    text: "",
    running: false,
    cancelled: false,
    asked: "",
    tables: [],
  };
  private readonly listeners = listenerSet();
  private stop = new AbortController();

  constructor(private readonly connectionId: string) {}

  readonly subscribe = this.listeners.subscribe;
  readonly snapshot = () => this.state;

  private set(next: Partial<SearchState>) {
    this.state = { ...this.state, ...next };
    this.listeners.notify();
  }

  readonly cancel = () => {
    this.stop.abort();
    this.set({ running: false, cancelled: true, asked: "" });
  };

  readonly start = async (text: string) => {
    this.stop.abort();
    const stop = new AbortController();
    this.stop = stop;
    this.set({ text, running: true, cancelled: false, asked: "", tables: [] });
    const done = new Set<string>();
    while (!stop.signal.aborted) {
      const dump = queryClient.getQueryData(dumpQuery(this.connectionId).queryKey);
      const next = dump && tableToAsk(dump, done);
      if (next) {
        done.add(idOf(next));
        this.set({ asked: next.name });
        const found = partialWhy(dump, next)
          ? {
              schema: next.schema,
              name: next.name,
              rows: 0,
              error: isBroken(dump) ? CUT_SHORT : STOPPED,
            }
          : await this.ask(next, text, stop.signal);
        if (!stop.signal.aborted) {
          this.set({ tables: [...this.state.tables, found] });
        }
      } else if (dump?.state === DumpState.READING) {
        this.set({ asked: "" });
        await new Promise((resolve) => window.setTimeout(resolve, PAUSE_MS));
      } else {
        this.set({ running: false, asked: "" });
        return;
      }
    }
  };

  private async ask(table: DumpTable, text: string, signal: AbortSignal): Promise<FoundIn> {
    const { schema, name } = table;
    try {
      const { count } = await untilRead(
        () =>
          client.countRows(
            { connectionId: this.connectionId, schema, name, filters: searching(text) },
            { signal },
          ),
        signal,
      );
      return { schema, name, rows: Number(count), error: "" };
    } catch (err) {
      return { schema, name, rows: 0, error: errorMessage(err) };
    }
  }
}

/** tableToAsk is the first table not asked yet that has rows, may have, or had where the dump is not all read. */
export function tableToAsk(dump: Dump, done: ReadonlySet<string>): DumpTable | undefined {
  return dump.tables.find(
    (t) => !done.has(idOf(t)) && (partialWhy(dump, t) !== "" || barren(dump, t) === ""),
  );
}

const searches = new Map<string, DumpSearch>();

/** useDumpSearch is the search of a connection's dump, kept as long as the page is. */
export function useDumpSearch(connectionId: string): [SearchState, DumpSearch] {
  let search = searches.get(connectionId);
  if (!search) {
    search = new DumpSearch(connectionId);
    searches.set(connectionId, search);
  }
  return [useSyncExternalStore(search.subscribe, search.snapshot, search.snapshot), search];
}
