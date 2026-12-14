import { figure, measureOf, READ, type Step } from "./plan";

/** A Pair is one place in two plans' trees, and the step each plan has there: one of them may have none. */
export interface Pair {
  path: string;
  depth: number;
  now?: Step;
  then?: Step;
}

/**
 * pairsOf matches two plans' steps by their place in the tree, a parent before its children: the roots, then the
 * first child of each with the first child of the other, and so on down. A step with no step in its place in the
 * other plan is a pair of one, and so is all under it.
 */
export function pairsOf(now: Step[], then: Step[]): Pair[] {
  const pairs: Pair[] = [];
  const walk = (a: Step | undefined, b: Step | undefined, depth: number) => {
    const one = a ?? b;
    if (!one) {
      return;
    }
    pairs.push({ path: one.path, depth, now: a, then: b });
    const children = Math.max(a?.children.length ?? 0, b?.children.length ?? 0);
    for (let i = 0; i < children; i++) {
      walk(now[a?.children[i] ?? -1], then[b?.children[i] ?? -1], depth + 1);
    }
  };
  walk(now[0], then[0], 0);
  return pairs;
}

/** NOTABLE is how far apart two numbers are, as a part of the earlier one, before the change is called better or worse. */
const NOTABLE = 0.1;

/** A Change is one number in both plans: how far this plan's is from the other's, where both have it. */
export interface Change {
  now?: number;
  then?: number;
  /** by is now less then. */
  by?: number;
  /** ratio is now over then, where then is not zero. */
  ratio?: number;
  /** tone says a number where less is better went down or up by enough to matter. */
  tone?: "better" | "worse";
}

/** changeOf compares a number of this plan with the other's. lessIsBetter gives a notable change its tone. */
export function changeOf(
  now: number | undefined,
  then: number | undefined,
  lessIsBetter = false,
): Change {
  if (now === undefined || then === undefined) {
    return { now, then };
  }
  const by = now - then;
  const notable = Math.abs(by) > NOTABLE * Math.abs(then);
  return {
    now,
    then,
    by,
    ratio: then === 0 ? undefined : now / then,
    tone: lessIsBetter && notable ? (by < 0 ? "better" : "worse") : undefined,
  };
}

/**
 * changeText says a change in words: by how much and by what part, "+1,200 ms (+48%)", a change of twice or more
 * as a factor, "(×3.1)", or that one plan has no number here.
 */
export function changeText(change: Change, format: (n: number) => string): string {
  const { now, then, by, ratio } = change;
  if (now === undefined && then === undefined) {
    return "";
  }
  if (then === undefined) {
    return "not in the other plan";
  }
  if (now === undefined) {
    return `was ${format(then)}`;
  }
  if (!by) {
    return "no change";
  }
  const amount = `${by > 0 ? "+" : "−"}${format(Math.abs(by))}`;
  if (ratio === undefined) {
    return amount;
  }
  const part =
    ratio >= 2
      ? `×${ratio >= 10 ? Math.round(ratio) : ratio.toFixed(1)}`
      : `${by > 0 ? "+" : "−"}${Math.max(1, Math.round(Math.abs(ratio - 1) * 100))}%`;
  return `${amount} (${part})`;
}

/** rowsOf is the rows a step is compared by: what it produced where the plans ran, else what was estimated. */
export function rowsOf(step: Step | undefined, analyzed: boolean): number | undefined {
  return step && figure(step.node, analyzed ? "actualRows" : "estimatedRows");
}

/** readsOf is what a step read itself, in bytes, where its engine reports it. */
export function readsOf(step: Step | undefined): number | undefined {
  return step && measureOf(step.node, READ)?.value;
}
