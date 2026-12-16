import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, renameSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

// When the machine gains or loses an address, as it does when a Docker network
// is created or removed, Chromium fails every request waiting for a socket with
// net::ERR_NETWORK_CHANGED, and no switch stops it. On Linux, this library keeps
// the kernel's messages about addresses, links, and routes from the browser.
const source = `
#define _GNU_SOURCE
#include <dlfcn.h>
#include <linux/netlink.h>
#include <string.h>
#include <sys/socket.h>

int bind(int fd, const struct sockaddr *addr, socklen_t len) {
	int (*next)(int, const struct sockaddr *, socklen_t) = dlsym(RTLD_NEXT, "bind");
	struct sockaddr_nl nl;
	int protocol = -1;
	socklen_t size = sizeof protocol;
	if (!addr || addr->sa_family != AF_NETLINK || len < sizeof nl ||
	    getsockopt(fd, SOL_SOCKET, SO_PROTOCOL, &protocol, &size) || protocol != NETLINK_ROUTE)
		return next(fd, addr, len);
	memcpy(&nl, addr, sizeof nl);
	nl.nl_groups = 0;
	return next(fd, (struct sockaddr *)&nl, sizeof nl);
}
`;

function library(): string {
  const dir = join(homedir(), ".cache", "steady-network");
  const hash = createHash("sha256").update(source).digest("hex").slice(0, 16);
  const path = join(dir, `${hash}-${process.arch}.so`);
  if (!existsSync(path)) {
    mkdirSync(dir, { recursive: true });
    const built = `${path}.${process.pid}`;
    execFileSync(
      process.env.CC ?? "cc",
      ["-shared", "-fPIC", "-O2", "-x", "c", "-o", built, "-", "-ldl"],
      { input: source },
    );
    renameSync(built, path);
  }
  return path;
}

function launchOptions(): { env?: Record<string, string | undefined> } {
  if (process.platform !== "linux") return {};
  try {
    return { env: { ...process.env, LD_PRELOAD: library() } };
  } catch (err) {
    console.warn("steady-network: a Docker network change can fail this run:", err);
    return {};
  }
}

export const steadyNetwork = launchOptions();
