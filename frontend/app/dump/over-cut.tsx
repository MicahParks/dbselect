import { useSyncExternalStore } from "react";

import { doubtful, doubtWords } from "~/backup/words";
import { wordOf } from "~/files/kinds";
import { ConfirmDialog } from "~/components/confirm-dialog";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import type { Dump, DumpTable } from "~/gen/dbselect/v1/dump_pb";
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
  /** doubts are the tables in doubt it would use, where the dump is whole. */
  doubts: DumpTable[];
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

/**
 * overCut does what uses the whole of some connections' dumps, asking first where one of them breaks off, or has a
 * table that was written to while it was made. table is the one it uses, where that is one alone.
 */
export function overCut(
  connections: (Connection | undefined)[],
  use: keyof typeof uses,
  run: () => void,
  table?: { schema: string; name: string },
) {
  const dumps = connections.flatMap((c) => {
    const dump = c && queryClient.getQueryData(dumpQuery(c.id).queryKey);
    return dump ? [dump] : [];
  });
  const doubtsOf = (dump: Dump) =>
    doubtful(dump).filter((t) => !table || (t.schema === table.schema && t.name === table.name));
  const broken = dumps.find(isBroken) ?? dumps.find((dump) => doubtsOf(dump).length > 0);
  if (broken) {
    const doubts = isBroken(broken) ? [] : doubtsOf(broken);
    set({ open: true, asked: { dump: broken, doubts, use: uses[use], run } });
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
      title={
        asked && asked.doubts.length > 0
          ? "Written to while the backup was taken"
          : `This ${wordOf(asked?.dump)} is cut short`
      }
      confirmLabel={asked?.use.action ?? "Continue"}
      onConfirm={() => {
        close();
        asked?.run();
      }}
      onCancel={close}
    >
      <p style={{ margin: 0 }}>
        {asked && asked.doubts.length > 0 ? (
          doubtWords(asked.doubts)
        ) : (
          <>
            {asked && missingWords(asked.dump)} {asked?.use.comesTo}
          </>
        )}
      </p>
    </ConfirmDialog>
  );
}
