import { useSyncExternalStore } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import type { Dump } from "~/gen/dbselect/v1/dump_pb";
import { queryClient } from "~/lib/api";
import { listenerSet } from "~/lib/listeners";
import { dumpQuery, isBroken, missingWords } from "./model";

/** Use is what is done with the whole of a dump, and what its missing rows then come to. */
interface Use {
  action: string;
  comesTo: string;
}

const uses = {
  compare: {
    action: "Compare anyway",
    comesTo: "What is not all in it can't be compared. The tables read whole can.",
  },
  export: { action: "Export anyway", comesTo: "This table was read whole." },
} satisfies Record<string, Use>;

interface Asked {
  dump: Dump;
  use: Use;
  run: () => void;
}

/** What was asked stays as the dialog closes, so its words do too. */
let state: { open: boolean; asked: Asked | null } = { open: false, asked: null };
const listeners = listenerSet();

function set(next: typeof state) {
  state = next;
  listeners.notify();
}

const close = () => set({ ...state, open: false });

/** overCut does what uses the whole of some connections' dumps, asking first where one of them breaks off. */
export function overCut(
  connections: (Connection | undefined)[],
  use: keyof typeof uses,
  run: () => void,
) {
  const broken = connections
    .map((c) => c && queryClient.getQueryData(dumpQuery(c.id).queryKey))
    .find((dump) => dump && isBroken(dump));
  if (broken) {
    set({ open: true, asked: { dump: broken, use: uses[use], run } });
  } else {
    run();
  }
}

/** OverCut asks before a dump that breaks off is used as if it were whole. */
export function OverCut() {
  const { open, asked } = useSyncExternalStore(
    listeners.subscribe,
    () => state,
    () => state,
  );
  return (
    <ConfirmDialog
      open={open}
      title="This dump is cut short"
      confirmLabel={asked?.use.action ?? "Continue"}
      onConfirm={() => {
        close();
        asked?.run();
      }}
      onCancel={close}
    >
      <p style={{ margin: 0 }}>
        {asked && missingWords(asked.dump)} {asked?.use.comesTo}
      </p>
    </ConfirmDialog>
  );
}
