import { useEffect } from "react";

import { SequencePanel } from "~/table/sequence-panel";
import { useWorkspace } from "~/workspace/context";
import type { Route } from "./+types/sequence";

export default function SequenceTab({ params }: Route.ComponentProps) {
  const { store } = useWorkspace();
  useEffect(() => {
    store.openSequence(params.schema, params.name);
  }, [store, params.schema, params.name]);
  return (
    <SequencePanel
      key={`${params.schema}.${params.name}`}
      schema={params.schema}
      name={params.name}
    />
  );
}
