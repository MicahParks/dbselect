import type { MessageInitShape } from "@bufbuild/protobuf";
import { keepPreviousData, queryOptions, useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";

import { Capability } from "~/gen/dbselect/v1/connection_pb";
import type { ChangeDependents, DependencyDirection } from "~/gen/dbselect/v1/dependency_pb";
import type { SchemaChangeSchema } from "~/gen/dbselect/v1/schema_compare_pb";
import { client } from "~/lib/api";
import { can } from "~/lib/engine";
import { useWorkspace } from "~/workspace/context";
import { type Named, objectKey, type Touch, touches, viewsInTheWay, viewsKey } from "./model";

/** Touched is what uses what the changes asked about drop or retype, as far as it is read. */
export interface Touched {
  all: Touch[];
  /** asked is whether any of the changes drops or retypes something, so there is something to read. */
  asked: boolean;
  /** reading is an answer to these changes still to come: all is then of the changes before them. */
  reading: boolean;
  /** error is why no answer came. */
  error: Error | null;
  retrying: boolean;
  again: () => void;
}

/**
 * useDependents asks what uses each thing the changes drop or retype, in one request. keyOf names an answer's change
 * as the caller knows it. Its key is under the relations', so a schema change reads it again.
 */
export function useDependents(
  schema: string,
  changes: MessageInitShape<typeof SchemaChangeSchema>[],
  keyOf: (change: ChangeDependents) => string,
  enabled = true,
): Touched {
  const { connection } = useWorkspace();
  const asked = enabled && can(connection, Capability.DEPENDENCIES) && changes.some(touches);
  const target = { connectionId: connection.id, schema };
  const key = useMemo(
    () =>
      // A sequence's numbers are bigints, which JSON does not write.
      JSON.stringify(changes, (_, value: unknown) =>
        typeof value === "bigint" ? value.toString() : value,
      ),
    [changes],
  );
  const read = useQuery({
    queryKey: ["relation", connection.id, "dependents", schema, key],
    queryFn: async ({ signal }): Promise<Touch[]> =>
      (await client.assessDependents({ target, changes }, { signal })).changes.map((change) => ({
        key: keyOf(change),
        change,
      })),
    enabled: asked,
    placeholderData: keepPreviousData,
    staleTime: 0,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  return {
    all: asked ? (read.data ?? []) : [],
    asked,
    reading: asked && (read.isPlaceholderData || (read.isFetching && !read.data)),
    error: asked ? read.error : null,
    retrying: read.isFetching,
    again: () => void read.refetch(),
  };
}

/** levelQuery reads what uses one object, or what it uses, one step away. Its key is under the relations'. */
export function levelQuery(
  connectionId: string,
  object: Named,
  column: string,
  direction: DependencyDirection,
) {
  const { kind, schema, name, table, id, type } = object;
  return queryOptions({
    queryKey: ["relation", connectionId, "dependencies", objectKey(object), column, direction],
    queryFn: ({ signal }) =>
      client.listDependencies(
        {
          connectionId,
          object: { kind, schema, name, table, id, type },
          column,
          direction,
        },
        { signal },
      ),
    staleTime: Infinity,
  });
}

/** Remake is the views in the way of type changes, and the consent to drop and make them again around the changes. */
export interface Remake {
  views: ReturnType<typeof viewsInTheWay>;
  /** offered is whether every one of them can be made again as it is. */
  offered: boolean;
  on: boolean;
  set: (on: boolean) => void;
  /** refs are the views to send: none while it is off. */
  refs: { schema: string; name: string }[];
}

/** remakeOf is the views in the way and whether remaking them is agreed to, which only views that can be allow. */
export function remakeOf(
  views: Remake["views"],
  agreed: boolean,
  set: (on: boolean) => void,
): Remake {
  const offered = views.length > 0 && views.every((v) => v.byHand === "");
  const on = offered && agreed;
  return {
    views,
    offered,
    on,
    set,
    refs: on ? views.map(({ schema, name }) => ({ schema, name })) : [],
  };
}

/** useRemake keeps the consent for these very views: with others in the way it is asked again. */
export function useRemake(all: readonly Touch[]): Remake {
  const [agreed, setAgreed] = useState("");
  const views = viewsInTheWay(all);
  const key = viewsKey(views);
  return remakeOf(views, agreed === key, (on) => setAgreed(on ? key : ""));
}
