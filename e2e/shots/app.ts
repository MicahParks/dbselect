// The app the shots show: the dev build of this tree, the compose databases its scenes open, and one instance of it
// served to a browser, on a config file written for it, with a call to its MCP server. A shot gets an instance of
// its own, so nothing one leaves in the app reaches the next.
import { execFileSync, spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, readdirSync, symlinkSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { type Config, writeConfig } from "./config.ts";

// Each database's own tools as shims that run them from their servers' images, as the e2e specs use them.
const TOOLS = fileURLToPath(new URL("../../dev/tools", import.meta.url));

// The dev build `just build` leaves in the tree, or another a flag or SHOTS_BINARY names: a build of a commit made
// apart from a tree others are changing.
export function appBinary(root: string, named?: string): string {
  const binary = named ?? join(root, "bin/dbselect-dev");
  if (!existsSync(binary)) {
    throw new Error(`no ${binary}: run \`just build\`, or name a dev build with --binary=<path>`);
  }
  return binary;
}

// PostgreSQL and the engines the chosen scenes open, started and made ready by dev/db.sh, which leaves running
// ones be.
export function startDatabases(root: string, engines: string[]) {
  execFileSync(join(root, "dev/db.sh"), [engines.join(",")], { cwd: root, stdio: "inherit" });
}

function caller(endpoint: string, token: string) {
  return async (tool: string, args: object = {}, client?: string): Promise<unknown> => {
    const response = await fetch(endpoint, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Accept: "application/json, text/event-stream",
        Authorization: `Bearer ${token}`,
        ...(client && { "User-Agent": client }),
      },
      body: JSON.stringify({
        jsonrpc: "2.0",
        id: 1,
        method: "tools/call",
        params: { name: tool, arguments: args },
      }),
    });
    const answer = (await response.json()) as {
      result?: { isError?: boolean; content: { text: string }[]; structuredContent?: unknown };
      error?: { message: string };
    };
    if (!response.ok || !answer.result || answer.result.isError) {
      throw new Error(
        `${tool}: ${answer.error?.message ?? answer.result?.content[0]?.text ?? response.status}`,
      );
    }
    return answer.result.structuredContent;
  };
}

export type App = Awaited<ReturnType<typeof startApp>>;

// The home directory of an instance that has one.
export const HOME = "/home/dana";

// The program that serves an instance, and its arguments. Tools it finds installed are the shims named, bound by
// bubblewrap over /usr/local/bin for this process alone, so a screen prints an install's path, not a scratch
// directory's. An instance at home has its directory as HOME, the only one under /home, so the full path of a file it
// opened is one a customer would have. bubblewrap passes no signal on: the instance is stopped as a process group of
// its own, and --die-with-parent stops it with the harness.
function command(binary: string, dir: string, args: string[], installed?: string[], home = false) {
  if (home) {
    const moved = "/home/.dbselect";
    const binds = ["--tmpfs", "/home", "--bind", dir, HOME, "--ro-bind", binary, moved];
    return {
      program: "bwrap",
      args: [
        "--die-with-parent",
        "--dev-bind",
        "/",
        "/",
        ...binds,
        "--chdir",
        HOME,
        moved,
        ...args,
      ],
      group: true,
    };
  }
  if (!installed) return { program: binary, args, group: false };
  const bin = join(dir, "usr-local-bin");
  mkdirSync(bin);
  for (const file of readdirSync(TOOLS)) {
    if (file.startsWith(".") || file.endsWith(".Dockerfile") || installed.includes(file)) {
      symlinkSync(join(TOOLS, file), join(bin, file));
    }
  }
  return {
    program: "bwrap",
    args: [
      "--die-with-parent",
      "--dev-bind",
      "/",
      "/",
      "--bind",
      bin,
      "/usr/local/bin",
      binary,
      ...args,
    ],
    group: true,
  };
}

export async function startApp(
  binary: string,
  dir: string,
  ports: { ui: number; mcp: number },
  options: { config?: (config: Config) => Config; installed?: string[]; home?: boolean } = {},
) {
  const ui = `localhost:${ports.ui}`;
  const endpoint = `http://localhost:${ports.mcp}/mcp`;
  // The same token every run: the AI clients page prints it, and a picture of it should not change.
  const token = createHash("sha256").update("dbselect just shots").digest("base64url");
  let log = "";
  // The config file is named from the instance's working directory, since the screens print the path they were
  // given: ~/.config/dbselect/config.json, not a temporary directory's. A file stands in for the machine's keyring,
  // as in the e2e specs, so a connection saved in a scene writes no password there. No site: the instance sends
  // nothing anywhere.
  const { program, args, group } = command(
    binary,
    dir,
    ["-ui", ui, "-site", "", "-keyring", "keyring.json"],
    options.installed,
    options.home,
  );
  const child = spawn(program, args, {
    cwd: dir,
    env: {
      ...process.env,
      ...(options.home && { HOME }),
      TZ: "UTC",
      DBSELECT_CONFIG: writeConfig(dir, `localhost:${ports.mcp}`, token, options.config),
    },
    stdio: ["ignore", "pipe", "pipe"],
    detached: group,
  });
  let closed = false;
  child.on("close", () => (closed = true));
  child.on("error", (error) => (log += `${program}: ${error.message}\n`));
  child.stdout.on("data", (chunk) => (log += chunk));
  child.stderr.on("data", (chunk) => (log += chunk));
  // Stopped once the instance's output closes, when it has let go of its ports for the next capture.
  const stop = () =>
    new Promise<void>((resolve) => {
      if (closed) return resolve();
      child.once("close", () => resolve());
      if (group) process.kill(-child.pid!, "SIGTERM");
      else child.kill();
    });
  for (let attempt = 0; attempt < 100; attempt++) {
    if (child.exitCode !== null) {
      throw new Error(
        `${binary} exited: are :${ports.ui} and :${ports.mcp} free (SHOTS_PORT, SHOTS_MCP_PORT)?\n${log}`,
      );
    }
    if (log.includes(`http://${ui}`) && log.includes(endpoint)) {
      return { url: `http://${ui}`, dir, stop, mcp: caller(endpoint, token) };
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  await stop();
  throw new Error(`${binary} did not serve ${ui} and ${endpoint}:\n${log}`);
}
