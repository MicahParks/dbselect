import { CommittedStore } from "./committed";
import { PendingStore } from "./pending";
import { StructureStore } from "./structure";

/**
 * TableStores is what is pending for one connection's tables, the changes to their rows and to their structure, and
 * the commits of rows that can be undone.
 */
export interface TableStores {
  committed: CommittedStore;
  pending: PendingStore;
  structure: StructureStore;
}

const stores = new Map<string, TableStores>();

/** tableStores is a connection's stores. They outlive the workspace screen, so leaving for the settings keeps them. */
export function tableStores(connectionId: string): TableStores {
  let found = stores.get(connectionId);
  if (!found) {
    found = {
      committed: new CommittedStore(),
      pending: new PendingStore(),
      structure: new StructureStore(),
    };
    stores.set(connectionId, found);
  }
  return found;
}

export function forgetStores(connectionId: string): void {
  stores.delete(connectionId);
}
