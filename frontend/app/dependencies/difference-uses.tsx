import { useMemo, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import type { SchemaDifference } from "~/gen/dbselect/v1/schema_compare_pb";
import { countOf } from "~/lib/text";
import {
  brokenBy,
  brokenRest,
  callName,
  type Touch,
  touchedName,
  viewsInTheWay,
  viewsKey,
} from "./model";
import { TouchedBlock, TouchedChip, useShown } from "./touched-block";
import { type Remake, remakeOf, type Touched, useDependents } from "./use-dependents";

/** CompareUses is what uses what a compare's differences drop or retype in the target, by difference. */
export interface CompareUses {
  of: (id: string) => Touched;
  remake: (id: string) => Remake;
  /** remakeViews are the views the ticked type changes drop and make again, by the consent on each row. */
  remakeViews: { schema: string; name: string }[];
  /** picked is what uses what the ticked differences drop or retype. */
  picked: Touched;
  /** list is what uses what any of them does. */
  list: Touched;
}

/** useDifferences asks what uses what these differences drop or retype, in one request, and files it by difference. */
function useDifferences(targetSchema: string, differences: readonly SchemaDifference[]) {
  const asked = useMemo(
    () => differences.flatMap((d) => (d.change ? [{ id: d.id, change: d.change }] : [])),
    [differences],
  );
  const changes = useMemo(() => asked.map((a) => a.change), [asked]);
  const touched = useDependents(targetSchema, changes, (c) => asked[c.change]?.id ?? "");
  const byId = useMemo(() => {
    const found = new Map<string, Touch[]>();
    for (const t of touched.all) {
      found.set(t.key, [...(found.get(t.key) ?? []), t]);
    }
    return found;
  }, [touched.all]);
  return { touched, byId };
}

/**
 * useCompareUses asks for the whole list, so every row has its answer, and for the ticked alone: what is dropped by the
 * same request is left out of an answer, and a view whose own drop is not ticked still stops its table's.
 */
export function useCompareUses(
  targetSchema: string,
  differences: readonly SchemaDifference[],
  picked: readonly SchemaDifference[],
): CompareUses {
  const [agreed, setAgreed] = useState<Readonly<Record<string, string>>>({});
  const list = useDifferences(targetSchema, differences);
  const ticked = useDifferences(targetSchema, picked);
  const ids = new Set(picked.map((d) => d.id));
  const of = (id: string) => {
    const { touched, byId } = ids.has(id) && ticked.byId.has(id) ? ticked : list;
    return { ...touched, all: byId.get(id) ?? [] };
  };
  const remake = (id: string) => {
    const views = viewsInTheWay(of(id).all);
    const key = viewsKey(views);
    return remakeOf(views, agreed[id] === key, (on) =>
      setAgreed((before) => ({ ...before, [id]: on ? key : "" })),
    );
  };
  const all = ticked.touched.all.filter((t) => ids.has(t.key));
  const agreedTo = all.filter((t) => remake(t.key).on);
  return {
    of,
    remake,
    remakeViews: viewsInTheWay(agreedTo).map(({ schema, name }) => ({ schema, name })),
    picked: { ...ticked.touched, all },
    list: list.touched,
  };
}

/** DifferenceUses is a difference's count of what uses it, which opens what that is under its row. */
export function DifferenceUses({ uses, id }: { uses: CompareUses; id: string }) {
  const shown = useShown();
  const touched = uses.of(id);
  const [first] = touched.all;
  return (
    <>
      <TouchedChip touches={touched.all} shown={shown} of={first && touchedName(first.change)} />
      {shown.open && first && (
        <div className="diff-detail enter">
          <TouchedBlock
            touched={touched}
            subject="this"
            heading="What this change touches"
            asked={shown.asked}
            remake={uses.remake(id)}
          />
        </div>
      )}
    </>
  );
}

/** ApplyUses says, before a compare is applied, what it leaves broken and which views it makes again. */
export function ApplyUses({ uses }: { uses: CompareUses }) {
  const broken = brokenBy(uses.picked.all);
  const { remakeViews: views } = uses;
  return (
    <>
      {broken.length > 0 && (
        <>
          {" "}
          <span className="mono">
            {broken.map((d) => (d.object ? callName(d.object) : "")).join(", ")}
          </span>{" "}
          {brokenRest(broken)}
        </>
      )}
      {views.length > 0 && (
        <>
          {" "}
          {countOf(views.length, "view is", "views are")} dropped and made again:{" "}
          <span className="mono">{views.map((v) => `${v.schema}.${v.name}`).join(", ")}</span>.
        </>
      )}
      {uses.picked.reading && " What uses these is still being read."}
    </>
  );
}

/** UsesUnread says that what uses what the differences drop or retype is not known, over their list. */
export function UsesUnread({ uses }: { uses: CompareUses }) {
  const { error, again, retrying } = uses.list.error ? uses.list : uses.picked;
  return error ? (
    <ErrorCallout
      title="What uses these could not be read"
      error={error}
      onRetry={again}
      retrying={retrying}
    />
  ) : null;
}
