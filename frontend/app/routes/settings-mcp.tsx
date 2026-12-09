import { useRevalidator } from "react-router";

import { fetchEngines, fetchSavedConnections } from "~/lib/session";
import { McpAccessList } from "~/settings/mcp-access";
import { McpClient } from "~/settings/mcp-client";
import { McpServer } from "~/settings/mcp-server";
import { SettingsHead } from "~/settings/row";
import type { Route } from "./+types/settings-mcp";

export async function clientLoader() {
  const [{ connections }, { engines }] = await Promise.all([
    fetchSavedConnections(),
    fetchEngines(),
  ]);
  return { saved: connections, engines };
}

/** SettingsMcp is the way from nothing to an AI client that reaches a database, in three steps. */
export default function SettingsMcp({ loaderData }: Route.ComponentProps) {
  const revalidator = useRevalidator();
  return (
    <div className="settings-body">
      <SettingsHead title="AI clients">
        dbSelect is an MCP server. An AI client on this machine, such as Claude Code, Claude
        Desktop, or Cursor, can list your tables, run SQL, and draw charts on the saved connections
        you turn on, and on no others.{" "}
        <a href="/docs/ai-clients" target="_blank" rel="noreferrer">
          AI clients in the docs
        </a>
      </SettingsHead>
      <div className="steps">
        <McpServer />
        <McpAccessList
          saved={loaderData.saved}
          engines={loaderData.engines}
          onChanged={() => void revalidator.revalidate()}
        />
        <McpClient saved={loaderData.saved} />
      </div>
    </div>
  );
}
