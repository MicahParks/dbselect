import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useLayoutEffect,
  useState,
} from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import { autofocus } from "~/lib/autofocus";
import { own } from "~/lib/events";
import { markOf } from "~/lib/mark";
import { label } from "~/lib/session";
import { formatCount } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { useWorkspace } from "./context";

/** SHOWN is how many statements the dialog draws; the rest are counted. */
const SHOWN = 100;

/** WriteAsk is what the window asks before it writes on a connection that confirms writes. */
export interface WriteAsk {
  /** title names the write, as the dialog's: "Commit 3 pending changes". */
  title: string;
  /** confirmLabel is the button that runs it. */
  confirmLabel: string;
  /** lead says what the statements are to the connection, or what the write does where there are none to show. */
  lead: ReactNode;
  /** statements are what will run: in hand, or asked of the server as the dialog opens. */
  statements?: string[] | ((signal: AbortSignal) => Promise<string[]>);
  /** danger asks on a connection that does not confirm writes, over what cannot be taken back. */
  danger?: boolean;
  /** ends says under the statements what becomes of the write. */
  ends?: ReactNode;
  /** details are what the write holds or leaves, under the statements: paragraphs and lists of its own. */
  details?: ReactNode;
  /** notes are what is said under each statement, by its place: the values it is sent. */
  notes?: ReactNode[];
  /** warning is what the write drops or cannot take back, which reddens the button. */
  warning?: ReactNode;
  run: () => void;
}

const AskContext = createContext<((ask: WriteAsk) => void) | null>(null);

/** useAskWrite opens the confirmation whatever the connection: for a write the server has already refused to run unasked. */
export function useAskWrite(): (ask: WriteAsk) => void {
  const open = useContext(AskContext);
  if (!open) {
    throw new Error("useAskWrite outside of a workspace");
  }
  return open;
}

/**
 * useConfirmedWrite is how a write of the window starts: at once, or on a connection that confirms writes after
 * the customer has seen what will run and said so.
 */
export function useConfirmedWrite(): (ask: WriteAsk) => void {
  const { connection } = useWorkspace();
  const open = useAskWrite();
  return useCallback(
    (ask) => (connection.confirmWrites ? open(ask) : ask.run()),
    [connection.confirmWrites, open],
  );
}

/** Asked is a write asked about, and the connection it writes to whatever the workspace shows by then. */
interface Asked {
  ask: WriteAsk;
  connection: Connection;
  round: number;
  open: boolean;
}

/**
 * ConfirmWritesHost holds the workspace's one confirmation, which every write of the window asks through. What is
 * asked is the connection's it was asked on: the workspace of another neither shows it nor can run it.
 */
export function ConfirmWritesHost({ children }: { children: ReactNode }) {
  const { connection } = useWorkspace();
  const [asked, setAsked] = useState<Asked | null>(null);
  const ask = useCallback(
    (next: WriteAsk) =>
      setAsked((last) => ({ ask: next, connection, round: (last?.round ?? 0) + 1, open: true })),
    [connection],
  );
  const close = useCallback(() => setAsked((last) => last && { ...last, open: false }), []);
  const { id } = connection;
  useLayoutEffect(
    () => () => setAsked((last) => (last?.connection.id === id ? { ...last, open: false } : last)),
    [id],
  );
  return (
    <AskContext value={ask}>
      {children}
      <ConfirmWrites
        open={asked?.open === true && asked.connection.id === id}
        connection={asked?.connection ?? connection}
        ask={asked?.ask}
        round={asked?.round ?? 0}
        onConfirm={() => {
          close();
          asked?.ask.run();
        }}
        onCancel={close}
      />
    </AskContext>
  );
}

function ConfirmWrites({
  open,
  connection,
  ask,
  round,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  connection: Connection;
  ask: WriteAsk | undefined;
  round: number;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const source = ask?.statements;
  const planned = useQuery({
    queryKey: ["confirm-writes", connection.id, round],
    queryFn: ({ signal }) => (typeof source === "function" ? source(signal) : []),
    enabled: open && typeof source === "function",
    gcTime: 0,
    staleTime: Infinity,
  });
  const statements = typeof source === "function" ? planned.data : source;
  const waiting = typeof source === "function" && planned.isPending;
  const mark = markOf(connection.color);
  return (
    <wa-dialog
      label={ask?.title ?? "Confirm"}
      className={`confirm-dialog confirm-writes${ask?.danger ? " confirm-danger" : ""}`}
      open={open}
      light-dismiss
      onwa-after-hide={own(onCancel)}
      data-mark-ink={mark?.["data-mark-ink"]}
      style={mark && { "--db-mark": connection.color }}
    >
      {ask?.danger && (
        <span slot="label" className="confirm-title">
          <FontAwesomeIcon icon={faTriangleExclamation} />
          <span>{ask.title}</span>
        </span>
      )}
      <div className="confirm-body">
        <p>
          {(connection.confirmWrites || ask?.danger) && (
            <>
              <span className="chip chip-name mark-chip" {...mark}>
                {label(connection)}
              </span>{" "}
              {ask?.danger ? null : "confirms writes. "}
            </>
          )}
          {ask?.lead}
        </p>
        {ask?.warning}
        {waiting && <Busy>Writing the statements…</Busy>}
        {planned.error && typeof source === "function" && (
          <ErrorCallout
            title="The statements could not be written"
            error={planned.error}
            onRetry={() => void planned.refetch()}
            retrying={planned.isFetching}
          />
        )}
        {statements && statements.length > 0 && (
          <ol className="confirm-writes-list" aria-label="What will run">
            {statements.slice(0, SHOWN).map((text, i) => (
              <li key={i}>
                <SqlText text={text} />
                {ask?.notes?.[i]}
              </li>
            ))}
          </ol>
        )}
        {statements && statements.length > SHOWN && (
          <p className="text-quiet">and {formatCount(statements.length - SHOWN)} more.</p>
        )}
        {ask?.ends && <p>{ask.ends}</p>}
        {ask?.details}
      </div>
      <wa-button slot="footer" ref={autofocus} appearance="plain" onClick={onCancel}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant={ask?.warning || ask?.danger ? "danger" : "brand"}
        disabled={waiting}
        onClick={onConfirm}
      >
        {ask?.confirmLabel ?? "Confirm"}
      </wa-button>
    </wa-dialog>
  );
}
