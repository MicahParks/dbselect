import { useEffect } from "react";
import { useSearchParams } from "react-router";

import { DefinitionPane } from "~/dump/definition";
import { isDump } from "~/files/model";
import { RoutinePanel } from "~/routine/routine-panel";
import { useWorkspace } from "~/workspace/context";
import type { Route } from "./+types/routine";

export default function RoutineRoute({ params }: Route.ComponentProps) {
  const { connection, store } = useWorkspace();
  const [search] = useSearchParams();
  useEffect(() => {
    store.openRoutine(params.schema, params.routine);
  }, [store, params.schema, params.routine]);
  if (isDump(connection)) {
    return <DefinitionPane schema={params.schema} kind="routine" value={params.routine} />;
  }
  return (
    <RoutinePanel
      key={`${params.schema}.${params.routine}`}
      schema={params.schema}
      id={params.routine}
      call={search.get("call") ?? undefined}
    />
  );
}
