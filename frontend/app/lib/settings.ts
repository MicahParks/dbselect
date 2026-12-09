import { queryOptions, useQuery } from "@tanstack/react-query";

import type { Settings } from "~/gen/dbselect/v1/settings_pb";
import { configClient, queryClient } from "./api";

// Settings are fetched for every visit to their pages: another browser, or a hand on the file, may have changed them.
const settingsQuery = queryOptions({
  queryKey: ["settings"],
  queryFn: () => configClient.getSettings({}),
  staleTime: 0,
});

export function fetchSettings() {
  return queryClient.fetchQuery(settingsQuery);
}

export function useSettings() {
  return useQuery(settingsQuery);
}

export function refreshSettings() {
  return queryClient.invalidateQueries({ queryKey: settingsQuery.queryKey });
}

const mcpTokenQuery = queryOptions({
  queryKey: ["mcpToken"],
  queryFn: async () => (await configClient.getMcpToken({})).token,
  staleTime: 0,
});

/** useMcpToken is the token an MCP client sends, empty until the MCP server is first on. */
export function useMcpToken() {
  return useQuery(mcpTokenQuery);
}

/** regenerateMcpToken replaces the token, refusing every client that holds the old one. */
export async function regenerateMcpToken() {
  await configClient.regenerateMcpToken({});
  await queryClient.invalidateQueries({ queryKey: mcpTokenQuery.queryKey });
}

/** movePasswordsToKeyring moves every password the config file holds into the keyring, and answers how many. */
export async function movePasswordsToKeyring() {
  const { movedCount } = await configClient.movePasswordsToKeyring({});
  await refreshSettings();
  return movedCount;
}

/** saveSettings replaces every setting. */
export async function saveSettings(settings: Settings) {
  const response = await configClient.updateSettings({ settings });
  await Promise.all([
    refreshSettings(),
    queryClient.invalidateQueries({ queryKey: mcpTokenQuery.queryKey }),
  ]);
  return response;
}

const PAGE_SIZES = [25, 50, 100, 250, 500, 1000];

/** pageSizes are the sizes a table's pager offers: the usual ones the server allows, and its default. */
export function pageSizes(defaultSize: number, maxSize: number): number[] {
  return [...new Set([defaultSize, ...PAGE_SIZES])]
    .filter((size) => size <= maxSize)
    .sort((a, b) => a - b);
}
