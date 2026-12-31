import { useEffect } from "react";
import { useSearchParams } from "react-router";

import { RoutinePanel } from "~/routine/routine-panel";
import { useWorkspace } from "~/workspace/context";
import type { Route } from "./+types/routine";

export default function RoutineRoute({ params }: Route.ComponentProps) {
  const { store } = useWorkspace();
  const [search] = useSearchParams();
  useEffect(() => {
    store.openRoutine(params.schema, params.routine);
  }, [store, params.schema, params.routine]);
  return (
    <RoutinePanel
      key={`${params.schema}.${params.routine}`}
      schema={params.schema}
      id={params.routine}
      call={search.get("call") ?? undefined}
    />
  );
}
