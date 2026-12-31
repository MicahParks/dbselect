import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faCheck } from "@fortawesome/sharp-solid-svg-icons/faCheck";
import { faCircleDot } from "@fortawesome/sharp-solid-svg-icons/faCircleDot";
import { faRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faRotateLeft";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useId } from "react";

import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { TransactionState } from "~/gen/dbselect/v1/result_pb";
import { endTransaction, isOpen, useTransaction } from "./consoles";
import { useWorkspace } from "./context";

export interface Refusal {
  commit: boolean;
  error: unknown;
}

/** TransactionControls shows a query tab's open transaction, with what ends it. */
export function TransactionControls({
  tabId,
  disabled,
  onRefused,
}: {
  tabId: string;
  disabled: boolean;
  onRefused: (refusal: Refusal | null) => void;
}) {
  const { connection } = useWorkspace();
  const uid = useId();
  const state = useTransaction(connection.id, tabId);
  const end = useMutation({
    mutationFn: (commit: boolean) => endTransaction(connection.id, tabId, commit),
    onSuccess: (_, commit) => {
      onRefused(null);
      notify(commit ? "Committed the transaction" : "Rolled back the transaction");
    },
    onError: (error, commit) => onRefused({ commit, error }),
  });
  const open = isOpen(state);
  const failed = state === TransactionState.FAILED;
  const busy = disabled || end.isPending;
  useCommands((): Command[] =>
    !open || busy
      ? []
      : [
          ...(failed
            ? []
            : [
                {
                  id: "query:commit",
                  group: "This query",
                  label: "Commit",
                  icon: faCheck,
                  keywords: "end transaction keep",
                  run: () => end.mutate(true),
                },
              ]),
          {
            id: "query:rollback",
            group: "This query",
            label: "Roll back",
            icon: faRotateLeft,
            keywords: "end transaction undo abort",
            run: () => end.mutate(false),
          },
        ],
  );
  if (!open) {
    return null;
  }
  return (
    <div className={failed ? "query-transaction failed pop" : "query-transaction pop"}>
      <span className="query-transaction-state" role="status">
        <FontAwesomeIcon icon={failed ? faTriangleExclamation : faCircleDot} />
        <span className="query-transaction-words">
          {failed ? "Transaction failed" : "Transaction open"}
        </span>
      </span>
      <span className="query-transaction-ends">
        {!failed && (
          <>
            <wa-button
              id={`${uid}commit`}
              size="s"
              variant="neutral"
              appearance="accent"
              disabled={busy}
              loading={end.isPending && end.variables}
              onClick={() => end.mutate(true)}
            >
              <FontAwesomeIcon icon={faCheck} />
              <span className="query-transaction-label">Commit</span>
            </wa-button>
            <wa-tooltip for={`${uid}commit`}>
              Keep what this tab changed
              {connection.file !== "" &&
                connection.sshHost !== "" &&
                `. Until you commit or roll back a change, an app on ${connection.sshHost} cannot write to this file`}
            </wa-tooltip>
          </>
        )}
        <wa-button
          id={`${uid}rollback`}
          size="s"
          variant={failed ? "danger" : "neutral"}
          appearance="outlined"
          disabled={busy}
          loading={end.isPending && !end.variables}
          onClick={() => end.mutate(false)}
        >
          <FontAwesomeIcon icon={faRotateLeft} />
          <span className="query-transaction-label">Rollback</span>
        </wa-button>
        <wa-tooltip for={`${uid}rollback`}>
          {failed
            ? "The database takes nothing more until this ends: undo what this tab changed"
            : "Undo what this tab changed"}
        </wa-tooltip>
      </span>
    </div>
  );
}
