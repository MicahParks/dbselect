import { queryOptions, useQuery } from "@tanstack/react-query";

import { TransactionState } from "~/gen/dbselect/v1/result_pb";
import { client, queryClient } from "~/lib/api";

/** Transactions is each query tab's transaction on its console, by the tab's id. A tab not listed has none. */
type Transactions = ReadonlyMap<string, TransactionState>;

const none: Transactions = new Map();

export function consolesQuery(connectionId: string) {
  return queryOptions({
    queryKey: ["consoles", connectionId],
    queryFn: async (): Promise<Transactions> => {
      const { consoles } = await client.listConsoles({ connectionId });
      return new Map(consoles.map((c) => [c.id, c.transaction]));
    },
    // The server rolls back a transaction left idle: look again while one is open.
    refetchInterval: (query) => (openCount(query.state.data ?? none) > 0 ? 30_000 : false),
    refetchOnWindowFocus: "always",
    // A transaction stays open while another connection is shown.
    gcTime: Infinity,
  });
}

export function useTransactions(connectionId: string): Transactions {
  return useQuery(consolesQuery(connectionId)).data ?? none;
}

export function useTransaction(connectionId: string, tabId: string): TransactionState {
  return useTransactions(connectionId).get(tabId) ?? TransactionState.NONE;
}

export function isOpen(state: TransactionState | undefined): boolean {
  return state === TransactionState.OPEN || state === TransactionState.FAILED;
}

export function openCount(transactions: Transactions): number {
  return [...transactions.values()].filter(isOpen).length;
}

/** anyTransaction reports a tab's transaction that is open on any connection. */
export function anyTransaction(): boolean {
  return queryClient
    .getQueriesData<Transactions>({ queryKey: ["consoles"] })
    .some(([, transactions]) => openCount(transactions ?? none) > 0);
}

/** forgetTransactions drops what was known of a closed connection's transactions, which closed with it. */
export function forgetTransactions(connectionId: string): void {
  queryClient.setQueryData(consolesQuery(connectionId).queryKey, none);
}

/** setTransaction records a tab's transaction as a request on its console reported it. */
export function setTransaction(connectionId: string, tabId: string, state: TransactionState): void {
  queryClient.setQueryData(consolesQuery(connectionId).queryKey, (old) =>
    new Map(old ?? none).set(tabId, state),
  );
}

/** refreshTransactions asks the server again, after a request on a console was refused. */
export function refreshTransactions(connectionId: string): void {
  void queryClient.invalidateQueries({ queryKey: consolesQuery(connectionId).queryKey });
}

export async function endTransaction(
  connectionId: string,
  tabId: string,
  commit: boolean,
): Promise<void> {
  const request = { connectionId, consoleId: tabId };
  try {
    const { transaction } = commit
      ? await client.commitTransaction(request)
      : await client.rollbackTransaction(request);
    setTransaction(connectionId, tabId, transaction);
  } catch (err) {
    refreshTransactions(connectionId);
    throw err;
  }
}

/** closeConsole closes a query tab's console, which rolls back its transaction. */
export function closeConsole(connectionId: string, tabId: string): void {
  queryClient.setQueryData(consolesQuery(connectionId).queryKey, (old) => {
    const next = new Map(old ?? none);
    next.delete(tabId);
    return next;
  });
  void client.closeConsole({ connectionId, consoleId: tabId }).catch(() => {
    // The connection may have closed first, which closed the console with it.
  });
}
