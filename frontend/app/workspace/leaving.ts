/** Leaving is what closing a connection would end or lose. */
export interface Leaving {
  /** unsaved are staged changes, and transactions the query tabs' open ones. */
  unsaved: boolean;
  transactions: number;
  debugging: number;
  filling: boolean;
  syncing: boolean;
  converting: boolean;
}

/** leavingLabel is the button that closes the connection all the same, named for the first of what it ends. */
export function leavingLabel(ends: Leaving): string {
  if (ends.unsaved) {
    return "Discard and disconnect";
  }
  if (ends.transactions > 0) {
    return "Roll back and disconnect";
  }
  if (ends.debugging > 0) {
    return "Stop and disconnect";
  }
  const going = [
    ends.filling && "the fill",
    ends.syncing && "the sync",
    ends.converting && "the conversion",
  ].filter((name) => name !== false);
  return `Stop ${going.length === 1 ? going[0] : "them"} and disconnect`;
}
