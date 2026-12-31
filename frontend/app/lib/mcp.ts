import {
  Capability,
  type Engine,
  type EngineTraits,
  McpAccess,
  Support,
} from "~/gen/dbselect/v1/connection_pb";
import { supports } from "./engine";

/** accessLevels are what a saved connection's AI access may be, the least first. */
export const accessLevels = [
  McpAccess.UNSPECIFIED,
  McpAccess.READ_ONLY,
  McpAccess.APPROVE_WRITES,
  McpAccess.READ_WRITE,
];

export const accessText: Record<McpAccess, string> = {
  [McpAccess.UNSPECIFIED]: "Off",
  [McpAccess.READ_ONLY]: "Read-only",
  [McpAccess.APPROVE_WRITES]: "Approve each write",
  [McpAccess.READ_WRITE]: "Read and write",
};

/** aiReadOnly reports an engine whose database enforces read-only for an AI client. */
export function aiReadOnly(engines: EngineTraits[], engine: Engine): boolean {
  return supports(
    engines.find((t) => t.engine === engine),
    Capability.AI_READ_ONLY,
  );
}

/**
 * asksToRead reports an engine that lets some write through a statement run read-only, or runs none so: with Approve
 * each write, a read waits for the customer there too.
 */
export function asksToRead(engines: EngineTraits[], engine: Engine): boolean {
  const traits = engines.find((t) => t.engine === engine);
  return !traits?.support.some(
    (s) => s.capability === Capability.AI_READ_ONLY && s.support === Support.FULL,
  );
}

/**
 * accessAllowed reports a level a saved connection may be given: no writing on a read-only connection, asked or not, and
 * read-only only where it is guarded, by an engine whose database enforces it (aiReadOnly) or by an AI login of
 * its own. The server holds the same rules.
 */
export function accessAllowed(level: McpAccess, readOnly: boolean, guarded: boolean): boolean {
  switch (level) {
    case McpAccess.READ_ONLY:
      return guarded;
    case McpAccess.APPROVE_WRITES:
    case McpAccess.READ_WRITE:
      return !readOnly;
    default:
      return true;
  }
}

/** allowedAccess is the most of level a saved connection may be given. */
export function allowedAccess(level: McpAccess, readOnly: boolean, guarded: boolean): McpAccess {
  const allowed = accessLevels.filter((l) => l <= level && accessAllowed(l, readOnly, guarded));
  return allowed.at(-1) ?? McpAccess.UNSPECIFIED;
}

/** aiLoginName is the login the read-only login dialog makes unless it is told another. */
export const aiLoginName = "dbselect_ai";

const passwordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789";

/**
 * newPassword is 24 letters and digits from the browser's random source, an upper-case letter, a lower-case one, and
 * a digit among them: what every engine's password policy takes, with nothing any script must quote.
 */
export function newPassword(): string {
  const random = new Uint32Array(24);
  for (;;) {
    crypto.getRandomValues(random);
    const password = Array.from(random, (n) => passwordAlphabet[n % passwordAlphabet.length]).join(
      "",
    );
    if (/[A-Z]/.test(password) && /[a-z]/.test(password) && /[0-9]/.test(password)) {
      return password;
    }
  }
}

/** desktopConfig is the entry Claude Desktop's config file takes to start dbSelect's bridge with appCommand. */
export function desktopConfig(appCommand: string[]): string {
  const [command, ...args] = appCommand;
  return JSON.stringify({ mcpServers: { dbselect: { command, args } } }, null, 2);
}

/** addCommand is the Claude Code command that adds this server, sending token when the server asks for one. */
export function addCommand(url: string, token?: string): string {
  const command = `claude mcp add --transport http dbselect ${url}`;
  return token ? `${command} --header "Authorization: Bearer ${token}"` : command;
}
