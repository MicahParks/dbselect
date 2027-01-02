import type { MessageInitShape } from "@bufbuild/protobuf";
import { durationFromMs, timestampMs } from "@bufbuild/protobuf/wkt";
import { useSyncExternalStore } from "react";

import { notify } from "~/components/toast";
import type {
  CheckDebugResponse,
  DebugCallSchema,
  DebugEnded,
  DebugStep,
  DebugVariable,
  GetDebugHoldsResponse,
} from "~/gen/dbselect/v1/debug_pb";
import type { WritesNeedConfirming } from "~/gen/dbselect/v1/dbselect_service_pb";
import type { CellSchema } from "~/gen/dbselect/v1/result_pb";
import { debugClient, errorMessage } from "~/lib/api";
import { listenerSet } from "~/lib/listeners";
import { runs } from "~/workspace/runs";
import { ofConnection, tabPlace, type TabPlace } from "~/workspace/tab-place";
import { breakpoints } from "./breakpoints";
import {
  frameKey,
  fresh,
  lineOf,
  outcomeOf,
  passesOf,
  requested,
  type Session,
  stopSays,
  told,
  Values,
  waitersSay,
} from "./model";

/** HOLDS_EVERY is how often what a run holds is read again while it stands, in milliseconds. */
const HOLDS_EVERY = 5000;

/** Listed are a frame's variables, or a variable's parts, as far as they are read at this stop. */
interface Listed {
  status: "reading" | "read" | "failed";
  variables: DebugVariable[];
  /** incomplete says why there may be more than are listed; next reads the page after these. */
  incomplete: string;
  next: string;
  reading: boolean;
  error?: unknown;
}

/** Watch is a variable read by a path the customer typed, at each stop. */
interface Watch {
  path: string;
  variable?: DebugVariable;
  error?: unknown;
}

/** Live is a debugging of a tab's routine: its session, and what the screen has read of it. */
export interface Live extends Session {
  place: TabPlace;
  connectionId: string;
  tabId: string;
  /** identity names the database the breakpoints are kept for. */
  identity: string;
  debugId: string;
  /** queryId is the tab's run that this debugging is. */
  queryId: string;
  /** name is the routine as its tab names it. */
  name: string;
  check: CheckDebugResponse;
  /** limit is how long it may stand paused, in milliseconds. */
  limit: number;
  noTransaction: boolean;
  stopOnExceptions: boolean;
  /** frame is the one whose source and variables are shown. */
  frame: number;
  /** resuming is a step asked for and not yet answered by the stream. */
  resuming: boolean;
  /** ending is how its end was asked for, until it has ended. */
  ending?: "stop" | "keep" | "rollback";
  extending: boolean;
  /** refusal is a request the run did not take, in the server's words, until the next one. */
  refusal?: { doing: string; error: unknown };
  /** listed are by frame and path, of this stop alone. */
  listed: ReadonlyMap<string, Listed>;
  /** open are the variables opened in place, by frame key and path, from stop to stop. */
  open: ReadonlySet<string>;
  watches: Watch[];
  holds?: GetDebugHoldsResponse;
  holdsError?: unknown;
  /** says is the latest thing to announce. */
  says: string;
  /** lost is why the stream itself ended, where it did not end as a run does. unstarted is one that never began. */
  lost?: string;
  unstarted: boolean;
}

/** Started is what asking for a run came to: it began, or the connection wants its writes confirmed first. */
interface Started {
  asks?: WritesNeedConfirming;
}

interface StartOptions {
  connectionId: string;
  tabId: string;
  identity: string;
  name: string;
  /** sql is the call as the tab writes it, which its run shows. */
  sql: string;
  call: MessageInitShape<typeof DebugCallSchema>;
  check: CheckDebugResponse;
  stopAtStart: boolean;
  stopOnExceptions: boolean;
  /** limit is the longest it may stand paused, in milliseconds. */
  limit: number;
  maxRows?: number;
  writesConfirmed: boolean;
  noTransaction: boolean;
}

const listedKey = (frame: number, path: string) => `${frame}\n${path}`;

/** holdersWaiting counts the sessions that wait for what a run holds. */
export function holdersWaiting(holds: GetDebugHoldsResponse | undefined): number {
  return holds?.locks.reduce((n, lock) => n + lock.waiting, 0) ?? 0;
}

/**
 * DebugStore keeps each tab's debugging outside its route, so a paused routine stays paused while another tab or
 * another connection is shown, and ends with its tab, its connection, or the window.
 */
class DebugStore {
  private lives = new Map<TabPlace, Live>();
  private values = new Map<TabPlace, Values>();
  private aborts = new Map<TabPlace, AbortController>();
  private timers = new Map<TabPlace, number>();
  private sent = new Map<TabPlace, string>();
  private shown = new Set<TabPlace>();
  private listeners = listenerSet();

  constructor() {
    breakpoints.subscribe(() => {
      for (const live of this.lives.values()) {
        void this.sendBreakpoints(live.place);
      }
    });
  }

  subscribe = (listener: () => void) => this.listeners.subscribe(listener);

  get(place: TabPlace): Live | undefined {
    return this.lives.get(place);
  }

  /** going is a tab's debugging that has not ended. */
  going(place: TabPlace): Live | undefined {
    const live = this.lives.get(place);
    return live && live.phase !== "ended" ? live : undefined;
  }

  /** goingIn are a connection's debuggings that have not ended, or with no connection every one. */
  goingIn(connectionId?: string): Live[] {
    return [...this.lives.values()].filter(
      (live) =>
        live.phase !== "ended" &&
        (connectionId === undefined || live.connectionId === connectionId),
    );
  }

  /** watched says whether a tab's pane is in sight, so what happens out of sight is told by a toast. */
  watched(place: TabPlace, on: boolean): void {
    if (on) {
      this.shown.add(place);
    } else {
      this.shown.delete(place);
    }
  }

  private patch(place: TabPlace, patch: Partial<Live> | ((live: Live) => Partial<Live>)): void {
    const live = this.lives.get(place);
    if (!live) {
      return;
    }
    this.lives.set(place, { ...live, ...(typeof patch === "function" ? patch(live) : patch) });
    this.listeners.notify();
  }

  /** start opens a run in place of the tab's last, and follows its stream to its end. */
  async start(options: StartOptions): Promise<Started> {
    const { connectionId, tabId, identity } = options;
    const place = tabPlace(connectionId, tabId);
    this.drop(place);
    const debugId = crypto.randomUUID();
    const abort = new AbortController();
    const points = breakpoints.all(identity);
    const begun: Live = {
      ...fresh,
      place,
      connectionId,
      tabId,
      identity,
      debugId,
      queryId: "",
      name: options.name,
      check: options.check,
      limit: options.limit,
      noTransaction: options.noTransaction,
      stopOnExceptions: options.stopOnExceptions,
      frame: 0,
      resuming: false,
      extending: false,
      listed: new Map(),
      open: new Set(),
      watches: [],
      says: "",
      unstarted: false,
    };
    this.lives.set(place, begun);
    this.values.set(place, new Values());
    this.aborts.set(place, abort);
    this.sent.set(place, signature(identity, options.stopOnExceptions));
    const stream = debugClient.startDebug(
      {
        connectionId,
        debugId,
        call: options.call,
        breakpoints: requested(points),
        stopOnExceptions: options.stopOnExceptions,
        // A run with nowhere to stop would only run: it stops on its first line instead.
        stopAtStart: options.stopAtStart || !points.some((p) => !p.disabled),
        pauseLimit: durationFromMs(options.limit),
        maxRows: options.maxRows,
        writesConfirmed: options.writesConfirmed,
        noTransaction: options.noTransaction,
      },
      { signal: abort.signal },
    );
    const store = this;
    const following = runs.followRoutine(tabId, connectionId, options.sql, async function* () {
      for await (const response of stream) {
        const { event } = response;
        if (event.case === "message" || event.case === "outputs" || event.case === "run") {
          yield { event };
        } else {
          store.hear(place, debugId, event);
        }
      }
    });
    this.patch(place, { queryId: runs.get(place)?.queryId ?? "" });
    const run = await following;
    const live = this.lives.get(place);
    if (live?.debugId !== debugId) {
      return {};
    }
    if (run.asks) {
      this.drop(place);
      return { asks: run.asks };
    }
    if (live.phase !== "ended") {
      // The stream ended and never said how: the run is gone with it.
      this.finish(place, { lost: run.error ?? "The debugger's connection to the app ended." });
    }
    return {};
  }

  private hear(place: TabPlace, debugId: string, event: Parameters<typeof told>[1]): void {
    const before = this.lives.get(place);
    if (before?.debugId !== debugId || before.phase === "ended") {
      return;
    }
    switch (event.case) {
      case "started":
        breakpoints.answered(before.identity, event.value.breakpoints);
        break;
      case "breakpoints":
        breakpoints.answered(before.identity, event.value.breakpoints);
        return;
    }
    const session = told(before, event);
    const patch: Partial<Live> = { ...session, resuming: false };
    if (event.case === "paused") {
      this.values.get(place)?.stopped();
      patch.frame = 0;
      patch.listed = new Map();
      patch.refusal = undefined;
      patch.says = session.refused !== "" ? `Still paused. ${session.refused}` : stopSays(session);
    } else if (event.case === "running") {
      patch.says = session.waiting === "" ? "" : `Waiting for a lock that ${session.waiting} holds`;
    } else if (event.case === "returned") {
      patch.says = session.wrote
        ? `${before.name} returned. Keep what it wrote, or roll it back?`
        : `${before.name} returned`;
    }
    this.patch(place, patch);
    if (event.case === "paused") {
      this.readStop(place);
      void this.readHolds(place);
      this.poll(place);
      if (!this.shown.has(place)) {
        notify(`${before.name}: ${stopSays(session).toLowerCase()}`, "neutral", 5000);
      }
    } else if (event.case === "returned") {
      void this.readHolds(place);
      if (!this.shown.has(place) && session.wrote) {
        notify(`${before.name} returned: keep what it wrote, or roll it back`, "warning", 8000);
      }
    } else if (event.case === "ended") {
      this.finish(place, {});
    }
  }

  /** finish settles a run that has ended, or whose stream went without saying so. */
  private finish(place: TabPlace, { lost }: { lost?: string }): void {
    window.clearInterval(this.timers.get(place));
    this.timers.delete(place);
    this.aborts.delete(place);
    const live = this.lives.get(place);
    if (!live) {
      return;
    }
    const outcome = live.ended && outcomeOf(live.ended, live.wrote, live.limit, live.noTransaction);
    const says = lost ?? (outcome ? `${live.name}: ${outcome.word}. ${outcome.says}` : "");
    this.patch(place, {
      phase: "ended",
      resuming: false,
      ending: undefined,
      extending: false,
      endTime: undefined,
      waiting: "",
      lost: live.ended ? undefined : lost,
      unstarted: !live.ended && live.phase === "starting",
      says,
    });
    if (!this.shown.has(place) && says !== "") {
      notify(says, outcome?.tone === "success" ? "success" : "warning", 8000);
    }
  }

  private poll(place: TabPlace): void {
    if (!this.timers.has(place)) {
      this.timers.set(
        place,
        window.setInterval(() => void this.readHolds(place), HOLDS_EVERY),
      );
    }
  }

  /** readHolds reads what the run's session holds now, and says so once when another session comes to wait. */
  async readHolds(place: TabPlace): Promise<void> {
    const live = this.going(place);
    if (!live || live.phase === "starting") {
      return;
    }
    const { connectionId, debugId } = live;
    try {
      const holds = await debugClient.getDebugHolds({ connectionId, debugId });
      const now = this.going(place);
      if (now?.debugId !== debugId) {
        return;
      }
      const waiting = holdersWaiting(holds);
      const first = waiting > 0 && holdersWaiting(now.holds) === 0;
      this.patch(place, {
        holds,
        holdsError: undefined,
        ...(first ? { says: `${waitersSay(waiting)} for what ${now.name} holds` } : {}),
      });
      if (first && !this.shown.has(place)) {
        notify(
          `${waitersSay(waiting)} for what ${now.name} holds while it is debugged`,
          "warning",
          8000,
        );
      }
    } catch (holdsError) {
      if (this.going(place)?.debugId === debugId) {
        this.patch(place, { holdsError });
      }
    }
  }

  /** readStop reads what is shown of a new stop: the frame's variables, those opened in place, and the watches. */
  private readStop(place: TabPlace): void {
    const live = this.lives.get(place);
    if (!live) {
      return;
    }
    void this.list(place, live.frame, "");
    for (const watch of live.watches) {
      void this.readWatch(place, watch.path);
    }
  }

  /** list reads a frame's variables, or with a path what the variable there holds, and then what is open under it. */
  private async list(place: TabPlace, frame: number, path: string, token = ""): Promise<void> {
    const live = this.lives.get(place);
    if (live?.phase !== "paused") {
      return;
    }
    const { connectionId, debugId, stops } = live;
    const key = listedKey(frame, path);
    const had = live.listed.get(key);
    const set = (entry: Listed) =>
      this.patch(place, (now) => ({ listed: new Map(now.listed).set(key, entry) }));
    const current = () => {
      const now = this.lives.get(place);
      return now?.debugId === debugId && now.stops === stops && now.phase === "paused";
    };
    set(
      token !== "" && had
        ? { ...had, reading: true }
        : { status: "reading", variables: [], incomplete: "", next: "", reading: true },
    );
    try {
      const page = await debugClient.listDebugVariables({
        connectionId,
        debugId,
        frame,
        path,
        pageToken: token,
      });
      if (!current()) {
        return;
      }
      const variables =
        token !== "" && had ? [...had.variables, ...page.variables] : page.variables;
      const frames = this.lives.get(place)!.frames;
      const within = frameKey(frames, frame);
      this.values.get(place)?.read(within, page.variables);
      set({
        status: "read",
        variables,
        incomplete: page.incomplete,
        next: page.nextPageToken,
        reading: false,
      });
      const open = this.lives.get(place)!.open;
      for (const v of page.variables) {
        if (v.expandable && open.has(`${within}\n${v.path}`)) {
          void this.list(place, frame, v.path);
        }
      }
    } catch (error) {
      if (current()) {
        set({
          status: "failed",
          variables: had?.variables ?? [],
          incomplete: "",
          next: "",
          reading: false,
          error,
        });
      }
    }
  }

  /** was is what a variable held at the stop before, where it holds something else now. */
  was(place: TabPlace, frame: number, variable: DebugVariable) {
    const live = this.lives.get(place);
    return live && this.values.get(place)?.was(frameKey(live.frames, frame), variable);
  }

  /** selectFrame shows another frame of the stack: its source and its variables. */
  selectFrame(place: TabPlace, frame: number): void {
    const live = this.lives.get(place);
    if (!live || live.frame === frame) {
      return;
    }
    this.patch(place, { frame });
    if (live.phase === "paused" && !live.listed.has(listedKey(frame, ""))) {
      void this.list(place, frame, "");
    }
  }

  /** toggleOpen opens a variable in place, or shuts it. It stays as it is left from stop to stop. */
  toggleOpen(place: TabPlace, variable: DebugVariable): void {
    const live = this.lives.get(place);
    if (!live) {
      return;
    }
    const key = `${frameKey(live.frames, live.frame)}\n${variable.path}`;
    const open = new Set(live.open);
    if (open.has(key)) {
      open.delete(key);
      this.patch(place, { open });
      return;
    }
    open.add(key);
    this.patch(place, { open });
    if (!live.listed.has(listedKey(live.frame, variable.path))) {
      void this.list(place, live.frame, variable.path);
    }
  }

  isOpen(live: Live, variable: DebugVariable): boolean {
    return live.open.has(`${frameKey(live.frames, live.frame)}\n${variable.path}`);
  }

  listedOf(live: Live, path: string): Listed | undefined {
    return live.listed.get(listedKey(live.frame, path));
  }

  /** more reads the next page of a frame's variables or of a variable's parts. */
  more(place: TabPlace, path: string): void {
    const live = this.lives.get(place);
    const listed = live?.listed.get(listedKey(live.frame, path));
    if (live && listed && listed.next !== "" && !listed.reading) {
      void this.list(place, live.frame, path, listed.next);
    }
  }

  /** again reads a list that failed once more. */
  again(place: TabPlace, path: string): void {
    const live = this.lives.get(place);
    if (live) {
      void this.list(place, live.frame, path);
    }
  }

  /** setVariable gives a variable of the frame shown one value, and shows it as the server then has it. */
  async setVariable(
    place: TabPlace,
    variable: DebugVariable,
    value: MessageInitShape<typeof CellSchema>,
  ): Promise<void> {
    const live = this.lives.get(place);
    if (live?.phase !== "paused") {
      return;
    }
    const { connectionId, debugId, frame, stops } = live;
    const answer = await debugClient.setDebugVariable({
      connectionId,
      debugId,
      frame,
      path: variable.path,
      value,
    });
    const now = this.lives.get(place);
    const after = answer.variable;
    if (!after || now?.debugId !== debugId || now.stops !== stops) {
      return;
    }
    this.values.get(place)?.set(frameKey(now.frames, frame), variable, after);
    const listed = new Map(now.listed);
    for (const [key, entry] of listed) {
      if (key.startsWith(`${frame}\n`) && entry.variables.some((v) => v.path === after.path)) {
        listed.set(key, {
          ...entry,
          variables: entry.variables.map((v) => (v.path === after.path ? after : v)),
        });
      }
    }
    this.patch(place, {
      listed,
      watches: now.watches.map((w) => (w.path === after.path ? { ...w, variable: after } : w)),
      says: `Set ${after.name}`,
    });
    // A part that was set changes what holds it, and what it held is read again where it is open.
    if (after.expandable && this.isOpen(now, after)) {
      void this.list(place, frame, after.path);
    }
  }

  /** watch reads a variable by a path typed, now and at each stop after. */
  watch(place: TabPlace, path: string): void {
    const live = this.lives.get(place);
    if (!live || path === "" || live.watches.some((w) => w.path === path)) {
      return;
    }
    this.patch(place, { watches: [...live.watches, { path }] });
    void this.readWatch(place, path);
  }

  unwatch(place: TabPlace, path: string): void {
    this.patch(place, (live) => ({ watches: live.watches.filter((w) => w.path !== path) }));
  }

  private async readWatch(place: TabPlace, path: string): Promise<void> {
    const live = this.lives.get(place);
    if (live?.phase !== "paused") {
      return;
    }
    const { connectionId, debugId, frame, stops } = live;
    const settle = (watch: Watch) => {
      const now = this.lives.get(place);
      if (now?.debugId === debugId && now.stops === stops) {
        this.patch(place, {
          watches: now.watches.map((w) => (w.path === path ? watch : w)),
        });
      }
    };
    try {
      const { variable } = await debugClient.getDebugVariable({
        connectionId,
        debugId,
        frame,
        path,
      });
      settle({ path, variable });
    } catch (error) {
      settle({ path, error });
    }
  }

  /** resume lets a paused run go on. The stream says where it stops next. */
  async resume(place: TabPlace, step: DebugStep): Promise<void> {
    const live = this.lives.get(place);
    if (live?.phase !== "paused" || live.resuming || live.ending) {
      return;
    }
    const { connectionId, debugId, stops } = live;
    this.patch(place, { resuming: true, refusal: undefined, refused: "" });
    try {
      await debugClient.resumeDebug({ connectionId, debugId, step });
    } catch (error) {
      const now = this.lives.get(place);
      if (now?.debugId === debugId && now.stops === stops && now.phase === "paused") {
        this.patch(place, {
          resuming: false,
          refusal: { doing: "The step was not taken", error },
          says: `The step was not taken. ${errorMessage(error)}`,
        });
      }
    }
  }

  /** extend gives a paused or a returned run its whole time again. */
  async extend(place: TabPlace): Promise<void> {
    const live = this.going(place);
    if (!live || live.extending || (live.phase !== "paused" && live.phase !== "returned")) {
      return;
    }
    const { connectionId, debugId, stops } = live;
    this.patch(place, { extending: true });
    try {
      const { endTime } = await debugClient.extendDebug({ connectionId, debugId });
      const now = this.going(place);
      if (now?.debugId === debugId && now.stops === stops && endTime) {
        this.patch(place, { endTime: timestampMs(endTime), says: "It has its whole time again" });
      }
    } catch (error) {
      if (this.going(place)?.debugId === debugId) {
        this.patch(place, { refusal: { doing: "It was given no more time", error } });
      }
    } finally {
      if (this.lives.get(place)?.debugId === debugId) {
        this.patch(place, { extending: false });
      }
    }
  }

  /**
   * end stops the run, or with keep commits what a routine that returned wrote. Where the server cannot be asked, the
   * stream is closed, which ends and rolls back the run too.
   */
  async end(place: TabPlace, keep = false): Promise<void> {
    const live = this.going(place);
    if (!live || live.ending) {
      return;
    }
    const { connectionId, debugId } = live;
    const returned = live.phase === "returned";
    this.patch(place, { ending: returned ? (keep ? "keep" : "rollback") : "stop" });
    try {
      const { ended } = await debugClient.endDebug({
        connectionId,
        debugId,
        keep: returned && keep,
      });
      this.closed(place, debugId, ended);
    } catch (error) {
      const now = this.going(place);
      if (now?.debugId !== debugId) {
        return;
      }
      if (returned && keep) {
        // Nothing is known to be committed: the choice is the customer's again.
        this.patch(place, {
          ending: undefined,
          refusal: { doing: "It was not kept", error },
        });
        return;
      }
      this.aborts.get(place)?.abort();
      this.finish(place, { lost: `Stopped. ${errorMessage(error)}` });
    }
  }

  /** closed takes the end EndDebug answered, where the stream has not said it first. */
  private closed(place: TabPlace, debugId: string, ended: DebugEnded | undefined): void {
    const now = this.lives.get(place);
    if (ended && now?.debugId === debugId && now.phase !== "ended") {
      this.hear(place, debugId, { case: "ended", value: ended });
    }
  }

  /** setStopOnExceptions changes whether the run stops at each exception as it is raised. */
  setStopOnExceptions(place: TabPlace, on: boolean): void {
    this.patch(place, { stopOnExceptions: on });
    void this.sendBreakpoints(place);
  }

  /** sendBreakpoints gives a run the breakpoints as they are kept now, where they are not what it was last sent. */
  private async sendBreakpoints(place: TabPlace): Promise<void> {
    const live = this.going(place);
    if (!live || live.phase === "starting") {
      return;
    }
    const { connectionId, debugId, identity, stopOnExceptions } = live;
    const now = signature(identity, stopOnExceptions);
    if (this.sent.get(place) === now) {
      return;
    }
    this.sent.set(place, now);
    try {
      const answer = await debugClient.setDebugBreakpoints({
        connectionId,
        debugId,
        breakpoints: requested(breakpoints.all(identity)),
        stopOnExceptions,
      });
      if (this.going(place)?.debugId === debugId) {
        breakpoints.answered(identity, answer.breakpoints);
        // A running run tells its passes itself, and may have told newer ones than this answer's.
        if (this.going(place)?.phase === "paused") {
          this.patch(place, { passes: passesOf(answer.passes) });
        }
      }
    } catch (error) {
      if (this.going(place)?.debugId === debugId) {
        this.sent.delete(place);
        this.patch(place, { refusal: { doing: "The breakpoints were not changed", error } });
      }
    }
  }

  /** tell has the tab read something out while a run is going. */
  tell(place: TabPlace, says: string): void {
    this.patch(place, { says });
  }

  /** close ends a closed tab's run, and forgets it. */
  async close(place: TabPlace): Promise<void> {
    if (this.going(place)) {
      await this.end(place);
    }
    this.drop(place);
  }

  /** stopAll ends a connection's runs before it is closed, so each is rolled back and none is left to its limit. */
  async stopAll(connectionId: string): Promise<void> {
    await Promise.all(this.goingIn(connectionId).map((live) => this.end(live.place)));
  }

  /** dismiss lets go of what a run that ended left on screen. */
  dismiss(place: TabPlace): void {
    if (this.lives.get(place)?.phase === "ended") {
      this.drop(place);
    }
  }

  /** drop forgets a tab's debugging, and closes its stream, which stops and rolls back a run not yet ended. */
  drop(place: TabPlace): void {
    this.aborts.get(place)?.abort();
    this.aborts.delete(place);
    window.clearInterval(this.timers.get(place));
    this.timers.delete(place);
    this.values.delete(place);
    this.sent.delete(place);
    if (this.lives.delete(place)) {
      this.listeners.notify();
    }
  }

  /** forget drops a closed connection's debuggings: the server ended them with it. */
  forget(connectionId: string): void {
    for (const place of ofConnection(this.lives.keys(), connectionId)) {
      this.drop(place);
    }
  }
}

/** signature is what a run was last sent of its breakpoints, to send them again only when they differ. */
function signature(identity: string, stopOnExceptions: boolean): string {
  return JSON.stringify([stopOnExceptions, requested(breakpoints.all(identity))]);
}

export const debugs = new DebugStore();

/** useDebug follows a tab's debugging: one going, or one that ended and still shows how. */
export function useDebug(place: TabPlace): Live | undefined {
  return useSyncExternalStore(
    debugs.subscribe,
    () => debugs.get(place),
    () => undefined,
  );
}

/** useDebugging counts a connection's debuggings that have not ended. */
export function useDebugging(connectionId: string): number {
  return useSyncExternalStore(
    debugs.subscribe,
    () => debugs.goingIn(connectionId).length,
    () => 0,
  );
}

/**
 * disconnectSays is what closing a connection does to the routines being debugged on it, for the question a
 * disconnect asks. A routine that commits as it runs has nothing rolled back.
 */
export function disconnectSays(connectionId: string): string {
  const going = debugs.goingIn(connectionId);
  const one = going.length === 1;
  const stopped = one
    ? "A routine is being debugged. It is stopped"
    : `${going.length} routines are being debugged. They are stopped`;
  if (going.some((live) => live.noTransaction)) {
    return `${stopped}. What a routine has already committed stays.`;
  }
  return `${stopped}, and what ${one ? "it" : "they"} wrote is rolled back.`;
}

/** anyDebugging reports a routine being debugged on any connection, which a closed window stops. */
export function anyDebugging(): boolean {
  return debugs.goingIn().length > 0;
}

/** debuggingTab is a tab's debugging that has not ended. */
export function debuggingTab(connectionId: string, tabId: string): Live | undefined {
  return debugs.going(tabPlace(connectionId, tabId));
}

/** stoppedSays is what closing the tab of a run that has not ended does to it, for the question a close asks. */
export function stoppedSays(live: Live): string {
  if (live.phase === "returned") {
    return `${live.name} has returned, and what it wrote is neither kept nor rolled back yet. Closing the tab rolls it back.`;
  }
  const at = live.phase === "paused" ? lineOf(live.frames[0]) : "";
  const where = at === "" ? "is being debugged" : `is being debugged, paused at ${at}`;
  return live.noTransaction
    ? `${live.name} ${where}. Closing the tab stops it. What it has already committed stays.`
    : `${live.name} ${where}. Closing the tab stops it, and what it wrote is rolled back.`;
}
