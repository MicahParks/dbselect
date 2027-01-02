import { useMutation } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";
import { useNavigate } from "react-router";

import { forgetConnection, syncingIn } from "~/compare/data-store";
import { ConfirmDialog } from "~/components/confirm-dialog";
import { convertingIn, forgetConversions } from "~/convert/store";
import { debugs, disconnectSays, useDebugging } from "~/debug/store";
import { client } from "~/lib/api";
import { refreshSession } from "~/lib/session";
import { forgetReport } from "~/report/store";
import { changesLabel } from "~/table/store";
import { forgetStores } from "~/table/stores";
import { fillingIn, forgetTestData } from "~/test-data/store";
import { forgetTransactions, openCount, useTransactions } from "./consoles";
import { useChangedTableCount, useWorkspace } from "./context";
import { forgetRuns } from "./forget";
import { leavingLabel } from "./leaving";

/** useDisconnect closes the workspace's connection: at once, or once what that ends or loses is agreed to. */
export function useDisconnect(): { ask: () => void; dialog: ReactNode } {
  const workspace = useWorkspace();
  const { connection, pending, structure } = workspace;
  const navigate = useNavigate();
  const disconnect = useMutation({
    mutationFn: async () => {
      await debugs.stopAll(connection.id);
      return client.disconnect({ connectionId: connection.id });
    },
    onSettled: async () => {
      forgetStores(connection.id);
      forgetConnection(connection.id);
      forgetConversions(connection.id);
      forgetTestData(connection.id);
      forgetReport(connection.id);
      forgetRuns(connection.id);
      forgetTransactions(connection.id);
      await refreshSession();
      await navigate("/", { viewTransition: true });
    },
  });
  const unsaved = useChangedTableCount(workspace) > 0;
  const transactions = openCount(useTransactions(connection.id));
  const debugging = useDebugging(connection.id);
  const [confirming, setConfirming] = useState(false);
  // What is under way on this connection when it is asked to close, which closing it stops.
  const [going, setGoing] = useState({ filling: false, syncing: false, converting: false });
  const ask = () => {
    const now = {
      filling: fillingIn(connection.id),
      syncing: syncingIn(connection.id),
      converting: convertingIn(connection.id),
    };
    setGoing(now);
    if (unsaved || transactions > 0 || debugging > 0 || Object.values(now).includes(true)) {
      setConfirming(true);
    } else {
      disconnect.mutate();
    }
  };
  return {
    ask,
    dialog: (
      <ConfirmDialog
        open={confirming}
        title="Disconnect"
        confirmLabel={leavingLabel({
          unsaved,
          transactions,
          debugging,
          ...going,
        })}
        busy={disconnect.isPending}
        onConfirm={() => disconnect.mutate()}
        onCancel={() => setConfirming(false)}
      >
        {unsaved && (
          <p style={{ margin: 0 }}>
            {changesLabel(pending.count() + structure.count())} of this connection will be lost. The
            database is not changed.
          </p>
        )}
        {transactions > 0 && (
          <p style={{ margin: 0 }}>
            {transactions === 1
              ? "A query tab's open transaction will be rolled back."
              : `${transactions} query tabs' open transactions will be rolled back.`}
          </p>
        )}
        {debugging > 0 && <p style={{ margin: 0 }}>{disconnectSays(connection.id)}</p>}
        {going.filling && (
          <p style={{ margin: 0 }}>
            Test data is being filled into this connection. Disconnecting stops the fill, and
            nothing of it is kept: every table goes back to as it was.
          </p>
        )}
        {going.converting && (
          <p style={{ margin: 0 }}>
            A conversion that reads or writes this connection is under way. Disconnecting stops it:
            finished tables stay in its target, and the table being copied is dropped.
          </p>
        )}
        {going.syncing && (
          <p style={{ margin: 0 }}>
            A data sync that reads or writes this connection is under way. Disconnecting stops it:
            it is one transaction, rolled back unless it has ended.
          </p>
        )}
      </ConfirmDialog>
    ),
  };
}
