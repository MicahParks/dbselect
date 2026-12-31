import { useEffect } from "react";

import { GraphPanel } from "~/dependencies/graph-panel";
import { useWorkspace } from "~/workspace/context";
import type { Route } from "./+types/dependencies";

export default function DependenciesTab({ params }: Route.ComponentProps) {
  const { store } = useWorkspace();
  const { schema, name } = params;
  const objectKind = Number(params.kind) || 0;
  const routineId = params.routineId ?? "";
  useEffect(() => {
    store.openDependencies({ objectKind, schema, name, routineId });
  }, [store, objectKind, schema, name, routineId]);
  return (
    <GraphPanel
      key={`${objectKind} ${schema}.${name} ${routineId}`}
      of={{ objectKind, schema, name, routineId }}
    />
  );
}
