import { useSyncExternalStore } from "react";

import type { Plan } from "~/gen/dbselect/v1/result_pb";
import { listenerSet } from "~/lib/listeners";
import { ofConnection, type TabPlace } from "./tab-place";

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
const kept = new Map<TabPlace, KeptPlan[]>();
const shows = new Map<TabPlace, PlanShow>();
const listeners = listenerSet();

/** keepPlan puts a plan first among its tab's, in memory until its connection closes. */
export function keepPlan(place: TabPlace, plan: KeptPlan): void {
  kept.set(place, [plan, ...(kept.get(place) ?? none)].slice(0, KEPT));
  listeners.notify();
}

/** keptPlans is a tab's plans, the newest first. */
export function keptPlans(place: TabPlace): KeptPlan[] {
  return kept.get(place) ?? none;
}

export function useKeptPlans(place: TabPlace): KeptPlan[] {
  return useSyncExternalStore(
    listeners.subscribe,
    () => keptPlans(place),
    () => none,
  );
}

/** usePlanShow is how a tab draws its plans, which it remembers from one plan to the next. */
export function usePlanShow(place: TabPlace): [PlanShow, (show: PlanShow) => void] {
  const show = useSyncExternalStore(
    listeners.subscribe,
    () => shows.get(place) ?? "tree",
    () => "tree" as const,
  );
  return [
    show,
    (next) => {
      shows.set(place, next);
      listeners.notify();
    },
  ];
}

/** forgetPlans drops a closed connection's plans. */
export function forgetPlans(connectionId: string): void {
  for (const place of ofConnection([...kept.keys(), ...shows.keys()], connectionId)) {
    kept.delete(place);
    shows.delete(place);
  }
}

const clock = new Intl.DateTimeFormat(undefined, { timeStyle: "medium" });

/** timeOfDay is when a plan arrived, as a clock shows it: plans of one tab are minutes apart. */
export function timeOfDay(at: number): string {
  return clock.format(at);
}
