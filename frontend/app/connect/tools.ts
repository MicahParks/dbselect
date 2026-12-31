import { ExternalTool } from "~/gen/dbselect/v1/connection_pb";
import type { ToolConnection, ToolFile } from "~/gen/dbselect/v1/config_service_pb";

/** toolName is what each tool an import reads from calls itself. */
export const toolName: Record<ExternalTool, string> = {
  [ExternalTool.UNSPECIFIED]: "another tool",
  [ExternalTool.AZURE_DATA_STUDIO]: "Azure Data Studio",
  [ExternalTool.DATAGRIP]: "DataGrip",
  [ExternalTool.DBEAVER]: "DBeaver",
  [ExternalTool.TABLEPLUS]: "TablePlus",
};

/** tools are the tools in the order the import lists them. */
export const tools = [
  ExternalTool.AZURE_DATA_STUDIO,
  ExternalTool.DATAGRIP,
  ExternalTool.DBEAVER,
  ExternalTool.TABLEPLUS,
];

/** importable is a connection that can be ticked. */
export const importable = (c: ToolConnection) => c.problem === "";

/** ticked is a connection an import takes unless told otherwise: one not saved yet, and not in a tool above. */
export const ticked = (c: ToolConnection) =>
  importable(c) && c.savedAs === "" && c.alsoIn === ExternalTool.UNSPECIFIED;

/** behind names the databases dbSelect does not connect to among the files' connections, and counts those left. */
export function behind(files: ToolFile[]): { count: number; databases: string[] } {
  const left = files.flatMap((f) => f.connections).filter((c) => c.database !== "");
  return { count: left.length, databases: [...new Set(left.map((c) => c.database))] };
}

/**
 * withLogin puts a username and a password in a connection URL, which holds one before its host or none: the URL's own
 * username stays where username is empty.
 */
export function withLogin(url: string, username: string, password: string): string {
  const parts = /^([a-z][a-z0-9+.-]*:\/\/)(?:([^:@/?#]*)(?::[^@/?#]*)?@)?(.*)$/i.exec(url);
  if (!parts) {
    return url;
  }
  const [, scheme = "", own = "", rest = ""] = parts;
  const user = username === "" ? own : encodeURIComponent(username);
  const secret = password === "" ? "" : `:${encodeURIComponent(password)}`;
  return `${scheme}${user}${secret}${user + secret === "" ? "" : "@"}${rest}`;
}

/** userOf is the username a connection URL names, or empty. */
export function userOf(url: string): string {
  const user = /^[a-z][a-z0-9+.-]*:\/\/([^:@/?#]*)(?::[^@/?#]*)?@/i.exec(url)?.[1] ?? "";
  return user === "" ? "" : decodeURIComponent(user);
}
