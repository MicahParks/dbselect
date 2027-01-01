/**
 * TabPlace names a tab of one open connection: what a tab ran and was given is that connection's. A tab's id alone is
 * not enough, since two connections to one database keep the same tabs, and a routine's tab is named by the routine.
 */
export type TabPlace = string & { readonly tabPlace: true };

export function tabPlace(connectionId: string, tabId: string): TabPlace {
  return `${connectionId}\n${tabId}` as TabPlace;
}

/** ofTab are the places among some of a tab, on every connection that shows it. */
export function ofTab(places: Iterable<TabPlace>, tabId: string): TabPlace[] {
  return [...places].filter((place) => place.slice(place.indexOf("\n") + 1) === tabId);
}

/** ofConnection are the places among some of a connection's tabs. */
export function ofConnection(places: Iterable<TabPlace>, connectionId: string): TabPlace[] {
  return [...places].filter((place) => place.startsWith(`${connectionId}\n`));
}
