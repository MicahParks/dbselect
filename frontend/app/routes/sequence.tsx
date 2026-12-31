import { useEffect } from "react";

import { DefinitionPane } from "~/dump/definition";
import { isDump } from "~/files/model";
import { SequencePanel } from "~/table/sequence-panel";
import { useWorkspace } from "~/workspace/context";
import type { Route } from "./+types/sequence";

export default function SequenceTab({ params }: Route.ComponentProps) {
  const { connection, store } = useWorkspace();
  useEffect(() => {
    store.openSequence(params.schema, params.name);
  }, [store, params.schema, params.name]);
  const Panel = isDump(connection) ? DumpedSequence : SequencePanel;
  return (
    <Panel key={`${params.schema}.${params.name}`} schema={params.schema} name={params.name} />
  );
}

function DumpedSequence({ schema, name }: { schema: string; name: string }) {
  return <DefinitionPane schema={schema} kind="sequence" value={name} />;
}
