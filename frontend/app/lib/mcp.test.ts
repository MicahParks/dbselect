import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  Capability,
  Engine,
  EngineTraitsSchema,
  McpAccess,
  Support,
} from "~/gen/dbselect/v1/connection_pb";
import {
  accessAllowed,
  addCommand,
  aiReadOnly,
  asksToRead,
  allowedAccess,
  desktopConfig,
  newPassword,
} from "./mcp";

describe("AI access", () => {
  const off = McpAccess.UNSPECIFIED;
  const ro = McpAccess.READ_ONLY;
  const ask = McpAccess.APPROVE_WRITES;
  const rw = McpAccess.READ_WRITE;

  it.each([
    [off, false, false, true],
    [ro, false, true, true],
    [ro, false, false, false],
    [ask, false, false, true],
    [ask, true, true, false],
    [rw, false, false, true],
    [rw, true, true, false],
  ])("allows %s on read-only %s, enforced %s: %s", (level, readOnly, enforced, want) => {
    expect(accessAllowed(level, readOnly, enforced)).toBe(want);
  });

  it.each([
    [ask, true, true, ro],
    [ask, true, false, off],
    [ask, false, false, ask],
    [rw, true, true, ro],
    [rw, true, false, off],
    [ro, false, false, off],
    [rw, false, false, rw],
    [off, false, true, off],
  ])("takes %s on read-only %s, enforced %s, to %s", (level, readOnly, enforced, want) => {
    expect(allowedAccess(level, readOnly, enforced)).toBe(want);
  });

  it("reads AI read-only from an engine's declaration", () => {
    const engines = [
      create(EngineTraitsSchema, {
        engine: Engine.POSTGRESQL,
        support: [{ capability: Capability.AI_READ_ONLY, support: Support.PARTIAL }],
      }),
      create(EngineTraitsSchema, {
        engine: Engine.MYSQL,
        support: [{ capability: Capability.AI_READ_ONLY, support: Support.NONE }],
      }),
      create(EngineTraitsSchema, {
        engine: Engine.MARIADB,
        support: [{ capability: Capability.AI_READ_ONLY, support: Support.NOT_APPLICABLE }],
      }),
    ];
    expect(aiReadOnly(engines, Engine.POSTGRESQL)).toBe(true);
    expect(aiReadOnly(engines, Engine.MYSQL)).toBe(false);
    expect(aiReadOnly(engines, Engine.MARIADB)).toBe(false);
    expect(aiReadOnly(engines, Engine.SQLITE)).toBe(false);
  });

  it("asks for a read too where the engine's read-only leaves a write out", () => {
    const engines = [
      create(EngineTraitsSchema, {
        engine: Engine.POSTGRESQL,
        support: [{ capability: Capability.AI_READ_ONLY, support: Support.FULL }],
      }),
      create(EngineTraitsSchema, {
        engine: Engine.TRINO,
        support: [{ capability: Capability.AI_READ_ONLY, support: Support.PARTIAL }],
      }),
    ];
    expect(asksToRead(engines, Engine.POSTGRESQL)).toBe(false);
    expect(asksToRead(engines, Engine.TRINO)).toBe(true);
    expect(asksToRead(engines, Engine.REDIS)).toBe(true);
  });
});

describe("desktopConfig", () => {
  const entry = (config: string) => JSON.parse(config).mcpServers.dbselect;

  it("starts the app's own command", () => {
    expect(
      entry(desktopConfig(["/opt/dbSelect/dbselect", "mcp", "-config", "/etc/dbselect.json"])),
    ).toEqual({
      command: "/opt/dbSelect/dbselect",
      args: ["mcp", "-config", "/etc/dbselect.json"],
    });
  });

  it("escapes a Windows path", () => {
    const config = desktopConfig(["C:\\Program Files\\dbSelect\\dbselect.exe", "mcp"]);
    expect(config).toContain('"C:\\\\Program Files\\\\dbSelect\\\\dbselect.exe"');
  });
});

describe("addCommand", () => {
  it("names the server's MCP address", () => {
    expect(addCommand("http://localhost:7432/mcp")).toBe(
      "claude mcp add --transport http dbselect http://localhost:7432/mcp",
    );
  });

  it("sends the token when the server asks for one", () => {
    expect(addCommand("http://localhost:7432/mcp", "abc")).toBe(
      'claude mcp add --transport http dbselect http://localhost:7432/mcp --header "Authorization: Bearer abc"',
    );
  });
});

describe("newPassword", () => {
  it("is 24 letters and digits, each kind a policy asks for among them, and new each time", () => {
    const passwords = Array.from({ length: 50 }, newPassword);
    for (const password of passwords) {
      expect(password).toMatch(/^[A-Za-z0-9]{24}$/);
      expect(password).toMatch(/[A-Z]/);
      expect(password).toMatch(/[a-z]/);
      expect(password).toMatch(/[0-9]/);
    }
    expect(new Set(passwords).size).toBe(passwords.length);
  });
});
