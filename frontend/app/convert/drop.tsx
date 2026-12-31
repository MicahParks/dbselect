import { useState } from "react";

import { DangerDialog } from "~/components/danger-dialog";
import { notify } from "~/components/toast";
import { errorMessage } from "~/lib/api";
import { countOf } from "~/lib/text";
import { useAskWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { createdIn, type Conversion, type ConvertState } from "./store";
import type { Names } from "./view";

/**
 * useDrop is the way to drop the tables a conversion made, and no other: it names each one first. On a
 * connection that confirms writes the one question is that connection's own.
 */
export function useDrop(store: Conversion, state: ConvertState, names: Names) {
  const { connection } = useWorkspace();
  const askWrite = useAskWrite();
  const [open, setOpen] = useState(false);
  const { run } = state;
  const places = createdIn(run);
  const made = places.map((place) => run.plan?.tables[place]?.target ?? String(place));
  const tables = countOf(made.length, "table");
  const lead = `This drops the ${tables} this conversion made in ${names.target}, with every row copied into ${made.length === 1 ? "it" : "them"}. No other table is touched, and ${names.source} is only read.`;
  const drop = (confirmed: boolean) =>
    void store
      .drop(confirmed)
      .then(() => notify(`Dropped ${tables} from ${names.target}.`))
      .catch((error: unknown) => notify(errorMessage(error), "danger", 8000));
  const ask = () => {
    if (!connection.confirmWrites) {
      setOpen(true);
      return;
    }
    askWrite({
      title: `Drop ${tables} from ${names.target}`,
      confirmLabel: `Drop ${tables}`,
      lead: "",
      warning: <p className="danger-lead">{lead}</p>,
      statements: made.map((name) => `DROP TABLE ${name}`),
      run: () => drop(true),
    });
  };
  const dialog = (
    <DangerDialog
      open={open}
      label={`Drop ${tables} from ${names.target}`}
      lead={lead}
      facts={made}
      factsLabel="Tables that are dropped"
      action={`Drop ${tables}`}
      onConfirm={() => {
        setOpen(false);
        drop(false);
      }}
      onClose={() => setOpen(false)}
    />
  );
  return { able: made.length > 0, ask, dialog };
}
