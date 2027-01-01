import { DesignStore } from "~/diagram/design-store";
import { CommittedStore } from "./committed";
import { PendingStore } from "./pending";
import { StructureStore } from "./structure";

/**
 * TableStores is what is pending for one connection's tables, the changes to their rows and to their structure, the
 * tables an ER diagram designs, and the commits of rows that can be undone.
 */
export interface TableStores {
  committed: CommittedStore;
  design: DesignStore;
  pending: PendingStore;
  structure: StructureStore;
}

const stores = new Map<string, TableStores>();

/** tableStores is a connection's stores. They outlive the workspace screen, so leaving for the settings keeps them. */
export function tableStores(connectionId: string): TableStores {
  let found = stores.get(connectionId);
  if (!found) {
    const structure = new StructureStore();
    found = {
      committed: new CommittedStore(),
      design: new DesignStore(structure),
      pending: new PendingStore(),
      structure,
    };
    stores.set(connectionId, found);
  }
  return found;
}

/** anyPending reports a change that waits on any connection, which goes with the window. */
export function anyPending(): boolean {
  return [...stores.values()].some(
    ({ design, pending, structure }) =>
      design.tableCount() + pending.changedTables().length + structure.changedTables().length > 0,
  );
}

export function forgetStores(connectionId: string): void {
  stores.delete(connectionId);
}
