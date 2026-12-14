import { useSyncExternalStore } from "react";

import type { Plan } from "~/gen/dbselect/v1/result_pb";
import { listenerSet } from "~/lib/listeners";

/** A KeptPlan is a plan a query tab drew, kept to compare a later one with. */
export interface KeptPlan {
  id: string;
  plan: Plan;
  /** sql is the statement the plan is of. */
  sql: string;
  /** at is when the plan arrived, in ms since the epoch. */
  at: number;
}

/** PlanShow is how a plan is drawn: its tree, its flame graph, or the text the database printed. */
export type PlanShow = "tree" | "flame" | "raw";

/** KEPT is how many plans a tab keeps: the oldest goes when one more arrives. */
export const KEPT = 10;

const none: KeptPlan[] = [];
const kept = new Map<string, KeptPlan[]>();
const shows = new Map<string, PlanShow>();
const listeners = listenerSet();

/** keepPlan puts a plan first among its tab's, in memory for the life of the page. */
export function keepPlan(tabId: string, plan: KeptPlan): void {
  kept.set(tabId, [plan, ...(kept.get(tabId) ?? none)].slice(0, KEPT));
  listeners.notify();
}

/** keptPlans is a tab's plans, the newest first. */
export function keptPlans(tabId: string): KeptPlan[] {
  return kept.get(tabId) ?? none;
}

export function useKeptPlans(tabId: string): KeptPlan[] {
  return useSyncExternalStore(
    listeners.subscribe,
    () => keptPlans(tabId),
    () => none,
  );
}

/** usePlanShow is how a tab draws its plans, which it remembers from one plan to the next. */
export function usePlanShow(tabId: string): [PlanShow, (show: PlanShow) => void] {
  const show = useSyncExternalStore(
    listeners.subscribe,
    () => shows.get(tabId) ?? "tree",
    () => "tree" as const,
  );
  return [
    show,
    (next) => {
      shows.set(tabId, next);
      listeners.notify();
    },
  ];
}

const clock = new Intl.DateTimeFormat(undefined, { timeStyle: "medium" });

/** timeOfDay is when a plan arrived, as a clock shows it: plans of one tab are minutes apart. */
export function timeOfDay(at: number): string {
  return clock.format(at);
}
