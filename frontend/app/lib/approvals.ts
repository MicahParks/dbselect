import { type Timestamp, timestampDate } from "@bufbuild/protobuf/wkt";
import { useEffect, useState, useSyncExternalStore } from "react";

import { type Approval, ApprovalState } from "~/gen/dbselect/v1/approval_service_pb";
import { approvalClient } from "./api";
import { listenerSet } from "./listeners";

/** RETRY_MS is how soon a lost watch is taken up again. */
const RETRY_MS = 1000;

// The server's list, newest first, as it last sent it.
let approvals: Approval[] = [];
const listeners = listenerSet();

async function watch(signal: AbortSignal): Promise<void> {
  while (!signal.aborted) {
    try {
      for await (const answer of approvalClient.watchApprovals({}, { signal })) {
        approvals = answer.approvals;
        listeners.notify();
      }
    } catch {
      // A server that restarts, or a page that leaves: the loop asks again, or ends.
    }
    await new Promise((resolve) => setTimeout(resolve, RETRY_MS));
  }
}

/** useWatchApprovals follows what AI clients ask to write, while on. A request waits for a window that is yet to. */
export function useWatchApprovals(on: boolean): void {
  useEffect(() => {
    if (!on) {
      return;
    }
    const watching = new AbortController();
    void watch(watching.signal);
    return () => watching.abort();
  }, [on]);
}

/** useApprovals is every request of this run of the app, newest first. */
export function useApprovals(): Approval[] {
  return useSyncExternalStore(listeners.subscribe, () => approvals);
}

/** waitingOf are the requests that wait to be approved, oldest first. */
export function waitingOf(all: Approval[]): Approval[] {
  return all.filter((a) => a.state === ApprovalState.WAITING).reverse();
}

/** decidedOf are the requests that no longer wait, newest first. */
export function decidedOf(all: Approval[]): Approval[] {
  return all.filter((a) => a.state !== ApprovalState.WAITING);
}

/** clientOf is what an AI client calls itself. */
export function clientOf(approval: Approval): string {
  return approval.client || "An AI client";
}

const clock = new Intl.DateTimeFormat(undefined, { timeStyle: "medium" });

/** clockOf is a moment of today, as a clock shows it. */
export function clockOf(time: Timestamp | undefined): string {
  return time ? clock.format(timestampDate(time)) : "";
}

/** secondsLeft is how long a request still waits, never less than none. */
export function secondsLeft(approval: Approval, now: number): number {
  const end = approval.expireTime ? timestampDate(approval.expireTime).getTime() : now;
  return Math.max(0, Math.ceil((end - now) / 1000));
}

/** leftText is seconds as a countdown: "4:12". */
export function leftText(seconds: number): string {
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}

/** useNow is the time, read again each second while on. */
export function useNow(on: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!on) {
      return;
    }
    setNow(Date.now());
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [on]);
  return now;
}

/** outcomeOf is a request that no longer waits, in a word and the chip it is drawn as. */
export function outcomeOf(state: ApprovalState): { word: string; chip: string } {
  switch (state) {
    case ApprovalState.RUNNING:
      return { word: "running", chip: "chip chip-brand" };
    case ApprovalState.DONE:
      return { word: "ran", chip: "chip chip-success" };
    case ApprovalState.FAILED:
      return { word: "failed", chip: "chip chip-danger" };
    case ApprovalState.REFUSED:
      return { word: "refused", chip: "chip" };
    case ApprovalState.EXPIRED:
      return { word: "expired", chip: "chip chip-quiet" };
    case ApprovalState.WITHDRAWN:
      return { word: "withdrawn", chip: "chip chip-quiet" };
    case ApprovalState.CLOSED:
      return { word: "dbSelect quit", chip: "chip chip-quiet" };
    case ApprovalState.CHANGED:
      return { word: "access changed", chip: "chip chip-quiet" };
  }
  return { word: "waiting", chip: "chip chip-highlight" };
}

/** outcomeWords say what became of a request that no longer waits, and what its client was told. */
export function outcomeWords(approval: Approval): string {
  const at = clockOf(approval.decideTime);
  const client = clientOf(approval);
  switch (approval.state) {
    case ApprovalState.DONE:
      return approval.clientLeft
        ? `You approved it at ${at}. It ran, but ${client} had stopped waiting and was told nothing.`
        : `You approved it at ${at}. It ran, and ${client} was sent the result.`;
    case ApprovalState.FAILED:
      return approval.clientLeft
        ? `You approved it at ${at}. ${client} stopped waiting while it ran, so dbSelect stopped it. ${client} was told nothing.`
        : `You approved it at ${at}. ${client} was sent the error.`;
    case ApprovalState.REFUSED:
      return approval.reason
        ? `You refused it at ${at}: “${approval.reason}” Nothing ran, and ${client} was told so, with your reason.`
        : `You refused it at ${at}. Nothing ran, and ${client} was told so.`;
    case ApprovalState.EXPIRED:
      return `It expired at ${at}. Nothing ran, and ${client} was told no one answered.`;
    case ApprovalState.WITHDRAWN:
      return `${client} stopped waiting at ${at}. Nothing ran.`;
    case ApprovalState.CLOSED:
      return `dbSelect quit at ${at}, as it waited. Nothing ran, and ${client} was told so.`;
    case ApprovalState.CHANGED:
      return `${approval.connection} changed in dbSelect's settings as it waited. Nothing ran, and ${client} was told so.`;
  }
  return "";
}

/** firstLines are a text's first lines that hold anything, for a place with room for no more. */
export function firstLines(text: string, count: number): string {
  return text
    .split("\n")
    .filter((line) => line.trim() !== "")
    .slice(0, count)
    .join("\n");
}
