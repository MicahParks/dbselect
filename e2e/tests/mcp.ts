import { spawn } from "node:child_process";
import { createInterface } from "node:readline";

import type { Page } from "@playwright/test";

import { managed } from "./config";

export interface ToolResult {
  failed: boolean;
  text: string;
  output: any;
}

/** toolResult is what a tools/call answered, as the specs read it. */
export function toolResult(result: any): ToolResult {
  return {
    failed: result.isError === true,
    text: result.content[0].text,
    output: result.structuredContent,
  };
}

/** mcpToken is the token the server asks for now, as the AI clients page shows it. */
export async function mcpToken(page: Page): Promise<string> {
  const response = await page.request.post("/dbselect.v1.ConfigService/GetMcpToken", { data: {} });
  return (await response.json()).token ?? "";
}

/** callTool calls one of the MCP server's tools as an AI client that takes a URL does, with the token. */
export async function callTool(page: Page, name: string, args: object = {}) {
  return page.request.post(managed().mcp, {
    headers: {
      Accept: "application/json, text/event-stream",
      Authorization: `Bearer ${await mcpToken(page)}`,
    },
    data: { jsonrpc: "2.0", id: 1, method: "tools/call", params: { name, arguments: args } },
  });
}

/** Entry is what Claude Desktop's config file holds for one server. */
interface Entry {
  command: string;
  args: string[];
}

/** desktopEntry is the entry the AI clients page gives for Claude Desktop, under that client's tab. */
export async function desktopEntry(page: Page): Promise<Entry> {
  await page.getByRole("tab", { name: "Claude Desktop" }).click();
  const shown = page.getByRole("textbox", { name: "Add it to Claude Desktop" });
  return JSON.parse(await shown.inputValue()).mcpServers.dbselect;
}

/**
 * startBridge starts an entry's command as Claude Desktop does, with none of the variables the servers under
 * test were started with, and speaks MCP on its stdio.
 */
export async function startBridge(entry: Entry) {
  const { DBSELECT_CONFIG: _, ...env } = process.env;
  const child = spawn(entry.command, entry.args, {
    env,
    stdio: ["pipe", "pipe", "ignore"],
  });
  const answers = createInterface({ input: child.stdout })[Symbol.asyncIterator]();
  const send = (message: object) => child.stdin.write(JSON.stringify(message) + "\n");
  let id = 0;
  const request = async (method: string, params: object = {}) => {
    send({ jsonrpc: "2.0", id: ++id, method, params });
    const { value, done } = await answers.next();
    if (done) {
      throw new Error(`the bridge left before answering ${method}`);
    }
    return JSON.parse(value).result;
  };
  await request("initialize", {
    protocolVersion: "2025-06-18",
    capabilities: {},
    clientInfo: { name: "e2e", version: "1" },
  });
  send({ jsonrpc: "2.0", method: "notifications/initialized" });
  return {
    tools: async (): Promise<string[]> =>
      (await request("tools/list")).tools.map((tool: { name: string }) => tool.name).sort(),
    tool: async (name: string, args: object = {}) =>
      toolResult(await request("tools/call", { name, arguments: args })),
    /** leave closes the bridge's input, as a client that quits does, and gives its exit code. */
    leave: () =>
      new Promise<number | null>((resolve) => {
        child.once("exit", resolve);
        child.stdin.end();
      }),
  };
}
