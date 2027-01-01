import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  Capability,
  Engine,
  EngineTraitsSchema,
  KerberosCredentials,
  McpAccess,
  PasswordStore,
  SavedConnectionSchema,
  SshTunnelSchema,
  Support,
  TnsAliasSchema,
} from "~/gen/dbselect/v1/connection_pb";
import {
  choiceOf,
  choices,
  cloudTarget,
  commanded,
  copyName,
  derivedPrincipal,
  fileKept,
  holdsReadOnly,
  kerberosOver,
  guarded,
  knownPooler,
  loginable,
  newDraft,
  sshCommanded,
  unplaced,
  takesPassword,
  traitsOf,
  withAILogin,
  withAlias,
  withEngine,
  withPooler,
  withPort,
  withReadOnly,
  withTarget,
  type Draft,
} from "./draft";
import { connectOf, draftOf, savedOf, splitJump } from "./entry";

const readOnly = [
  { capability: Capability.AI_READ_ONLY, support: Support.FULL },
  { capability: Capability.READ_ONLY_SESSION, support: Support.PARTIAL },
];
const engines = [
  // A server engine whose Kerberos sign-in names a database user too.
  create(EngineTraitsSchema, {
    engine: Engine.POSTGRESQL,
    defaultPort: 5432,
    tlsModes: ["disable", "require"],
    kerberos: true,
    kerberosUsername: true,
    kerberosServicePrincipal: "postgres/<host>",
    pooler: true,
    support: readOnly,
  }),
  create(EngineTraitsSchema, {
    engine: Engine.MYSQL,
    defaultPort: 3306,
    tlsModes: ["required"],
    support: readOnly,
  }),
  create(EngineTraitsSchema, {
    engine: Engine.MARIADB,
    defaultPort: 3306,
    requestedAs: Engine.MYSQL,
    support: readOnly,
  }),
  create(EngineTraitsSchema, { engine: Engine.SQLITE, file: true, support: readOnly }),
  // A server engine whose database holds neither a session nor a statement read-only, and whose server's Kerberos
  // principal is named from its host.
  create(EngineTraitsSchema, {
    engine: Engine.SQLSERVER,
    defaultPort: 1433,
    kerberos: true,
    kerberosServicePrincipal: "MSSQLSvc/<host>:<port>",
    support: [
      { capability: Capability.AI_READ_ONLY, support: Support.NONE },
      { capability: Capability.READ_ONLY_SESSION, support: Support.NONE },
    ],
  }),
  create(EngineTraitsSchema, {
    engine: Engine.ORACLE,
    defaultPort: 1521,
    tlsModes: ["disable", "require", "verify"],
    kerberos: true,
  }),
  // A server engine that signs in with an API key, or as no one.
  create(EngineTraitsSchema, {
    engine: Engine.ELASTICSEARCH,
    defaultPort: 9200,
    tlsModes: ["disable", "require", "verify"],
    apiKey: true,
  }),
  // A server engine that signs in with a JWT and presents a client certificate.
  create(EngineTraitsSchema, {
    engine: Engine.TRINO,
    defaultPort: 8080,
    tlsPort: 8443,
    tlsModes: ["disable", "require", "verify-ca", "verify"],
    kerberos: true,
    jwt: true,
    clientCertificate: true,
  }),
  create(EngineTraitsSchema, {
    engine: Engine.DYNAMODB,
    defaultPort: 443,
    tlsModes: ["disable", "verify"],
  }),
];
const unenforced = Engine.SQLSERVER;
// An engine of two protocols, Kerberos over the second alone.
const clickhouse = create(EngineTraitsSchema, {
  engine: Engine.CLICKHOUSE,
  defaultPort: 9000,
  tlsModes: ["disable", "require", "verify"],
  kerberos: true,
  kerberosServicePrincipal: "HTTP/<host>",
  protocols: [
    { name: "native", label: "Native", defaultPort: 9000, tlsPort: 9440 },
    { name: "http", label: "HTTP", defaultPort: 8123, tlsPort: 8443, kerberos: true },
  ],
});

describe("traitsOf", () => {
  it("finds MariaDB's own", () => {
    expect(traitsOf(engines, Engine.MARIADB)?.requestedAs).toBe(Engine.MYSQL);
  });

  it("has nothing for an engine the server lacks", () => {
    expect(traitsOf([], Engine.POSTGRESQL)).toBeUndefined();
  });
});

describe("the picker", () => {
  it("leaves out MariaDB, which MySQL's entry reaches", () => {
    expect(choices(engines).map((t) => t.engine)).not.toContain(Engine.MARIADB);
  });

  it.each([
    [Engine.MARIADB, Engine.MYSQL],
    [Engine.MYSQL, Engine.MYSQL],
    [Engine.SQLITE, Engine.SQLITE],
  ])("shows %s under %s", (engine, want) => {
    expect(choiceOf(engines, engine)).toBe(want);
  });
});

describe("newDraft", () => {
  it("starts on the first engine and its port", () => {
    expect(newDraft(engines, false)).toMatchObject({
      engine: Engine.POSTGRESQL,
      port: "5432",
      source: "fields",
      host: "localhost",
    });
  });

  it("keeps its password in the keyring on a machine that has one, in the config file otherwise", () => {
    expect(newDraft(engines, true).passwordStore).toBe(PasswordStore.KEYRING);
    expect(newDraft(engines, false).passwordStore).toBe(PasswordStore.UNSPECIFIED);
  });
});

describe("withEngine", () => {
  it("takes the engine's port and drops the last engine's TLS mode", () => {
    const draft = { ...newDraft(engines, false), tlsMode: "require" };
    expect(withEngine(draft, Engine.MYSQL, engines)).toMatchObject({
      engine: Engine.MYSQL,
      port: "3306",
      tlsMode: "",
    });
  });

  it("leaves the URL form when the engine opens a file", () => {
    const draft = { ...newDraft(engines, false), source: "url" as const };
    expect(withEngine(draft, Engine.SQLITE, engines).source).toBe("fields");
    expect(withEngine(draft, Engine.MYSQL, engines).source).toBe("url");
  });

  it.each([
    [McpAccess.READ_ONLY, Engine.MYSQL, McpAccess.READ_ONLY],
    [McpAccess.READ_ONLY, unenforced, McpAccess.UNSPECIFIED],
    [McpAccess.READ_WRITE, unenforced, McpAccess.READ_WRITE],
  ])("takes AI access %s to engine %s as %s", (access, engine, want) => {
    const draft = { ...newDraft(engines, false), mcpAccess: access };
    expect(withEngine(draft, engine, engines).mcpAccess).toBe(want);
  });
});

describe("a read-only session", () => {
  it("is held where the engine declares it", () => {
    expect(holdsReadOnly(engines, Engine.POSTGRESQL)).toBe(true);
    expect(holdsReadOnly(engines, unenforced)).toBe(false);
  });

  it("goes when the picker moves to an engine that cannot hold one", () => {
    const draft = { ...newDraft(engines, false), readOnly: true, mcpAccess: McpAccess.READ_ONLY };
    expect(withEngine(draft, unenforced, engines)).toMatchObject({
      readOnly: false,
      mcpAccess: McpAccess.UNSPECIFIED,
    });
  });
});

describe("withReadOnly", () => {
  it.each([
    [McpAccess.READ_WRITE, true, Engine.POSTGRESQL, McpAccess.READ_ONLY],
    [McpAccess.READ_WRITE, false, Engine.POSTGRESQL, McpAccess.READ_WRITE],
    [McpAccess.READ_ONLY, true, Engine.POSTGRESQL, McpAccess.READ_ONLY],
    [McpAccess.UNSPECIFIED, true, Engine.POSTGRESQL, McpAccess.UNSPECIFIED],
    [McpAccess.READ_WRITE, true, unenforced, McpAccess.UNSPECIFIED],
  ])(
    "with AI access %s and read-only %s on engine %s leaves AI access %s",
    (access, readOnly, engine, want) => {
      const draft = withReadOnly(
        { ...newDraft(engines, false), engine, mcpAccess: access },
        readOnly,
        engines,
      );
      expect(draft).toMatchObject({ readOnly, mcpAccess: want });
    },
  );
});

describe("copyName", () => {
  it.each([
    ["prod", [], "prod copy"],
    ["prod", ["prod", "prod copy"], "prod copy 2"],
    ["prod", ["prod copy", "prod copy 2"], "prod copy 3"],
  ])("names a copy of %s among %j %s", (name, taken, want) => {
    expect(copyName(name, taken)).toBe(want);
  });
});

describe("a saved connection through the form", () => {
  const server = create(SavedConnectionSchema, {
    name: "warehouse",
    engine: Engine.MARIADB,
    readOnly: true,
    confirmWrites: true,
    kind: "billing",
    color: "#dc2626",
    mcpAccess: McpAccess.READ_ONLY,
    ssh: { host: "bastion", port: 2222, user: "ops" },
    source: {
      case: "fields",
      value: {
        engine: Engine.MARIADB,
        target: {
          case: "server",
          value: {
            host: "db.internal",
            port: 3307,
            database: "app",
            username: "reader",
            password: "hunter2",
            tlsMode: "required",
          },
        },
      },
    },
  });

  it("fills every field, the password included", () => {
    expect(draftOf(server, engines)).toMatchObject({
      name: "warehouse",
      engine: Engine.MARIADB,
      source: "fields",
      host: "db.internal",
      port: "3307",
      database: "app",
      username: "reader",
      password: "hunter2",
      tlsMode: "required",
      readOnly: true,
      confirmWrites: true,
      kind: "billing",
      color: "#dc2626",
      mcpAccess: McpAccess.READ_ONLY,
      ssh: true,
      sshHost: "bastion",
      sshPort: "2222",
      sshUser: "ops",
    });
  });

  it("is saved as it was read, MariaDB still MariaDB", () => {
    const saved = create(SavedConnectionSchema, savedOf(draftOf(server, engines), engines));
    expect(saved.source).toEqual(server.source);
    expect(saved.ssh).toEqual(server.ssh);
    expect(saved.name).toBe("warehouse");
    expect(saved.readOnly).toBe(true);
    expect(saved.confirmWrites).toBe(true);
    expect(saved.kind).toBe("billing");
    expect(saved.color).toBe("#dc2626");
    expect(saved.mcpAccess).toBe(McpAccess.READ_ONLY);
  });

  it("keeps a URL whole and sends no fields", () => {
    const url = create(SavedConnectionSchema, {
      name: "remote",
      engine: Engine.POSTGRESQL,
      source: { case: "url", value: "postgres://admin:hunter2@db.example.com/prod" },
    });
    const draft = draftOf(url, engines);
    expect(draft).toMatchObject({
      source: "url",
      url: "postgres://admin:hunter2@db.example.com/prod",
    });
    expect(savedOf(draft, engines).source).toEqual({
      case: "url",
      value: "postgres://admin:hunter2@db.example.com/prod",
    });
  });

  it("reads a file, on this machine or on an SSH server", () => {
    const file = create(SavedConnectionSchema, {
      name: "notes",
      engine: Engine.SQLITE,
      source: {
        case: "fields",
        value: { engine: Engine.SQLITE, target: { case: "file", value: "/data/notes.db" } },
      },
    });
    const here = draftOf(file, engines);
    expect(here.file).toBe("/data/notes.db");
    const source = {
      case: "fields",
      value: { engine: Engine.SQLITE, target: { case: "file", value: "/data/notes.db" } },
    };
    expect(savedOf(here, engines)).toMatchObject({ name: "notes", ssh: undefined, source });
    const there = { ...here, ssh: true, sshHost: " app.example.com " };
    expect(savedOf(there, engines)).toMatchObject({ ssh: { host: "app.example.com" }, source });
    const ssh = create(SshTunnelSchema, { host: "app.example.com" });
    const saved = create(SavedConnectionSchema, { ...file, ssh });
    expect(draftOf(saved, engines)).toMatchObject({ ssh: true, sshHost: "app.example.com" });
  });

  it("does not look on this machine for a file on a server not yet named", () => {
    const draft = withEngine(newDraft(engines, true), Engine.SQLITE, engines);
    expect(unplaced(draft, engines)).toBe(false);
    expect(unplaced({ ...draft, ssh: true }, engines)).toBe(true);
    expect(unplaced({ ...draft, ssh: true, sshHost: " " }, engines)).toBe(true);
    expect(unplaced({ ...draft, ssh: true, sshHost: "app" }, engines)).toBe(false);
  });

  it("says where a file's connection and its SSH secret are kept", () => {
    const file = withEngine(newDraft(engines, true), Engine.SQLITE, engines);
    const there: Draft = { ...file, ssh: true, sshHost: "app" };
    const tests: Record<string, { draft: Draft; want: string }> = {
      "on this machine": { draft: { ...file, sshSignIn: "password" }, want: "config file." },
      "by the agent": { draft: there, want: "config file." },
      "a passphrase in the keyring": {
        draft: { ...there, sshSignIn: "key", sshPassphraseStore: PasswordStore.KEYRING },
        want: "its SSH key's passphrase to this machine's keyring.",
      },
      "a password in the config file": {
        draft: { ...there, sshSignIn: "password", sshPasswordStore: PasswordStore.UNSPECIFIED },
        want: "its SSH password in plain text.",
      },
      "a password a command prints": {
        draft: { ...there, sshSignIn: "password", sshPasswordStore: PasswordStore.COMMAND },
        want: "the command that prints its SSH password.",
      },
    };
    for (const [name, { draft, want }] of Object.entries(tests)) {
      expect(fileKept(draft), name).toContain(want);
    }
  });

  it("takes a tunnel's server for no file's, nor a file's for a tunnel's", () => {
    const tunnel = { ...newDraft(engines, true), ssh: true, sshHost: "bastion" };
    const file = withEngine(tunnel, Engine.SQLITE, engines);
    expect(file).toMatchObject({ ssh: false, sshHost: "bastion" });
    expect(withEngine({ ...file, ssh: true }, Engine.POSTGRESQL, engines).ssh).toBe(false);
  });

  it("leaves an SSH port that was not set empty", () => {
    const tunneled = create(SavedConnectionSchema, {
      name: "tunneled",
      engine: Engine.POSTGRESQL,
      ssh: { host: "bastion" },
      source: { case: "url", value: "postgres://db.internal/app" },
    });
    expect(draftOf(tunneled, engines)).toMatchObject({ sshPort: "", sshUser: "" });
  });
});

describe("savedOf and connectOf", () => {
  const draft = {
    ...newDraft(engines, false),
    name: "  local  ",
    database: "app",
    username: "me",
    port: "not a number",
  };

  it("trims the name and sends a port that is not a number as none", () => {
    expect(savedOf(draft, engines)).toMatchObject({
      name: "local",
      source: { case: "fields", value: { target: { case: "server", value: { port: 0 } } } },
    });
  });

  it("says where the password is kept, as the saved connection it was read from did", () => {
    expect(savedOf(newDraft(engines, true), engines).passwordStore).toBe(PasswordStore.KEYRING);
    const kept = create(SavedConnectionSchema, {
      name: "remote",
      engine: Engine.POSTGRESQL,
      passwordStore: PasswordStore.KEYRING,
      source: { case: "url", value: "postgres://admin:hunter2@db.example.com/prod" },
    });
    expect(draftOf(kept, engines).passwordStore).toBe(PasswordStore.KEYRING);
    const plain = create(SavedConnectionSchema, {
      ...kept,
      passwordStore: PasswordStore.UNSPECIFIED,
    });
    expect(savedOf(draftOf(plain, engines), engines).passwordStore).toBe(PasswordStore.UNSPECIFIED);
  });

  it("sends a command as its arguments, with no password a field held before", () => {
    const typed = {
      ...draft,
      password: "typed-before",
      passwordStore: PasswordStore.COMMAND,
      passwordCommand: 'op read "op://Prod/my db/password"',
    };
    expect(savedOf(typed, engines)).toMatchObject({
      passwordStore: PasswordStore.COMMAND,
      passwordCommand: ["op", "read", "op://Prod/my db/password"],
      source: { case: "fields", value: { target: { case: "server", value: { password: "" } } } },
    });
    const read = create(SavedConnectionSchema, {
      name: "prod",
      engine: Engine.POSTGRESQL,
      passwordStore: PasswordStore.COMMAND,
      passwordCommand: ["op", "read", "op://Prod/my db/password"],
      source: { case: "url", value: "postgres://admin@db.example.com/prod" },
    });
    expect(draftOf(read, engines).passwordCommand).toBe('op read "op://Prod/my db/password"');
    expect(savedOf(draftOf(read, engines), engines).passwordCommand).toEqual(read.passwordCommand);
  });

  it("sends no command with another store, nor for a database that is a file", () => {
    const left = { ...draft, passwordCommand: "pass show db" };
    expect(savedOf({ ...left, passwordStore: PasswordStore.KEYRING }, engines)).toMatchObject({
      passwordStore: PasswordStore.KEYRING,
      passwordCommand: [],
    });
    const file = withEngine(
      { ...left, passwordStore: PasswordStore.COMMAND },
      Engine.SQLITE,
      engines,
    );
    expect(commanded(file, engines)).toBe(false);
    expect(savedOf(file, engines)).toMatchObject({
      passwordStore: PasswordStore.UNSPECIFIED,
      passwordCommand: [],
    });
  });

  it("opens the same target once, with no name, no AI access, and no word of where a password is kept", () => {
    const once = connectOf(
      { ...draft, mcpAccess: McpAccess.READ_WRITE, passwordStore: PasswordStore.KEYRING },
      engines,
    );
    expect(once).not.toHaveProperty("name");
    expect(once).not.toHaveProperty("mcpAccess");
    expect(once).not.toHaveProperty("passwordStore");
    expect(once.source).toEqual(savedOf(draft, engines).source);
  });

  it("marks a connection opened once as a saved one: its color, and a confirm before writes", () => {
    const marked = { ...draft, color: "#2563eb", confirmWrites: true };
    expect(connectOf(marked, engines)).toMatchObject({ color: "#2563eb", confirmWrites: true });
    expect(savedOf(marked, engines)).toMatchObject({ color: "#2563eb", confirmWrites: true });
    expect(connectOf(draft, engines)).toMatchObject({ color: "", confirmWrites: false });
  });

  it("sends the engine picked beside a URL, whose scheme may name none, and not beside fields", () => {
    const https = withEngine(
      { ...draft, source: "url", url: "https://elastic:password@localhost:9200" },
      Engine.ELASTICSEARCH,
      engines,
    );
    expect(connectOf(https, engines)).toMatchObject({
      source: { case: "url", value: "https://elastic:password@localhost:9200" },
      engine: Engine.ELASTICSEARCH,
    });
    expect(savedOf(https, engines).engine).toBe(Engine.ELASTICSEARCH);
    expect(connectOf(draft, engines).engine).toBeUndefined();
    expect(savedOf(draft, engines).engine).toBeUndefined();
  });

  it("sends a tunnel only when one is switched on and has a host", () => {
    expect(connectOf({ ...draft, ssh: true }, engines).ssh).toBeUndefined();
    expect(connectOf({ ...draft, sshHost: "bastion" }, engines).ssh).toBeUndefined();
    expect(
      connectOf({ ...draft, ssh: true, sshHost: "bastion", sshPort: "22" }, engines).ssh,
    ).toEqual({
      host: "bastion",
      port: 22,
      user: "",
      jump: [],
      signIn: { case: undefined },
    });
  });
});

describe("an SSH tunnel through jump hosts with a key file", () => {
  const tunnel = create(SavedConnectionSchema, {
    name: "warehouse",
    engine: Engine.POSTGRESQL,
    ssh: {
      host: "db-bastion",
      port: 2222,
      user: "ops",
      jump: ["ops@edge:2222", "bastion2"],
      signIn: {
        case: "keyFile",
        value: {
          path: "~/.ssh/prod_ed25519",
          passphrase: "phrase",
          passphraseStore: PasswordStore.KEYRING,
        },
      },
    },
    source: { case: "url", value: "postgres://db.internal/app" },
  });

  it("fills the jump hosts as one line and the key file's fields", () => {
    expect(draftOf(tunnel, engines)).toMatchObject({
      ssh: true,
      sshJump: "ops@edge:2222, bastion2",
      sshSignIn: "key",
      sshKeyFile: "~/.ssh/prod_ed25519",
      sshPassphrase: "phrase",
      sshPassphraseStore: PasswordStore.KEYRING,
    });
  });

  it("is saved as it was read", () => {
    const saved = create(SavedConnectionSchema, savedOf(draftOf(tunnel, engines), engines));
    expect(saved.ssh).toEqual(tunnel.ssh);
  });

  it("starts on the agent, the passphrase bound for the keyring where there is one", () => {
    expect(newDraft(engines, true)).toMatchObject({
      sshSignIn: "agent",
      sshPassphraseStore: PasswordStore.KEYRING,
    });
    expect(newDraft(engines, false).sshPassphraseStore).toBe(PasswordStore.UNSPECIFIED);
  });

  it.each([
    ["", []],
    ["edge", ["edge"]],
    [" ops@edge:2222 ,bastion2, ", ["ops@edge:2222", "bastion2"]],
    [",,edge,,", ["edge"]],
  ])("splits the jump hosts %j into %j", (line, want) => {
    expect(splitJump(line)).toEqual(want);
  });

  const keyed = { ...draftOf(tunnel, engines), sshKeyFile: " ~/.ssh/prod_ed25519 " };

  it("sends no key file on the agent, whatever the form still holds", () => {
    expect(savedOf({ ...keyed, sshSignIn: "agent" }, engines).ssh?.signIn).toEqual({
      case: undefined,
    });
  });

  it("sends a passphrase command's arguments and no passphrase", () => {
    const command = {
      ...keyed,
      sshPassphraseStore: PasswordStore.COMMAND,
      sshPassphraseCommand: "op read 'op://Prod/ssh key/password'",
    };
    expect(savedOf(command, engines).ssh?.signIn).toEqual({
      case: "keyFile",
      value: {
        path: "~/.ssh/prod_ed25519",
        passphrase: "",
        passphraseStore: PasswordStore.COMMAND,
        passphraseCommand: ["op", "read", "op://Prod/ssh key/password"],
      },
    });
    expect(sshCommanded(command)).toBe("passphrase");
  });

  it.each([
    ["the keyring", { sshPassphraseStore: PasswordStore.KEYRING }, undefined],
    [
      "the agent",
      { sshSignIn: "agent" as const, sshPassphraseStore: PasswordStore.COMMAND },
      undefined,
    ],
    ["no tunnel", { ssh: false, sshPassphraseStore: PasswordStore.COMMAND }, undefined],
    ["a command", { sshPassphraseStore: PasswordStore.COMMAND }, "passphrase"],
    [
      "a password's command",
      { sshSignIn: "password" as const, sshPasswordStore: PasswordStore.COMMAND },
      "password",
    ],
    [
      "a password in the keyring",
      { sshSignIn: "password" as const, sshPasswordStore: PasswordStore.KEYRING },
      undefined,
    ],
  ])("runs an SSH command only once saved: %s is %s", (_, patch, want) => {
    expect(sshCommanded({ ...keyed, ...patch })).toBe(want);
  });
});

describe("an SSH tunnel that signs in with a password", () => {
  const tunnel = create(SavedConnectionSchema, {
    name: "warehouse",
    engine: Engine.POSTGRESQL,
    ssh: {
      host: "db-bastion",
      port: 22,
      user: "ops",
      jump: ["ops@edge:2222"],
      signIn: {
        case: "password",
        value: { password: "tunnel-pw", passwordStore: PasswordStore.KEYRING },
      },
    },
    source: { case: "url", value: "postgres://db.internal/app" },
  });

  it("fills the password's fields", () => {
    expect(draftOf(tunnel, engines)).toMatchObject({
      sshSignIn: "password",
      sshPassword: "tunnel-pw",
      sshPasswordStore: PasswordStore.KEYRING,
    });
  });

  it("is saved as it was read", () => {
    const saved = create(SavedConnectionSchema, savedOf(draftOf(tunnel, engines), engines));
    expect(saved.ssh).toEqual(tunnel.ssh);
  });

  it("starts bound for the keyring where there is one", () => {
    expect(newDraft(engines, true).sshPasswordStore).toBe(PasswordStore.KEYRING);
    expect(newDraft(engines, false).sshPasswordStore).toBe(PasswordStore.UNSPECIFIED);
  });

  it("sends a password command's arguments and no password", () => {
    const command = {
      ...draftOf(tunnel, engines),
      sshPasswordStore: PasswordStore.COMMAND,
      sshPasswordCommand: "op read op://Prod/bastion/password",
    };
    expect(savedOf(command, engines).ssh?.signIn).toEqual({
      case: "password",
      value: {
        password: "",
        passwordStore: PasswordStore.COMMAND,
        passwordCommand: ["op", "read", "op://Prod/bastion/password"],
      },
    });
  });

  it("sends no password on the agent, whatever the form still holds", () => {
    const agent = { ...draftOf(tunnel, engines), sshSignIn: "agent" as const };
    expect(savedOf(agent, engines).ssh?.signIn).toEqual({ case: undefined });
  });
});

describe("a Kerberos sign-in", () => {
  const kerberos = {
    ...newDraft(engines, true),
    engine: Engine.ORACLE,
    name: "oracle",
    host: "oracle.example.com",
    port: "1521",
    username: "typed before",
    password: "secret",
    kerberos: true,
    kerberosCredentials: KerberosCredentials.KEYTAB,
    kerberosPrincipal: "alice@EXAMPLE.COM",
    kerberosKdc: "kdc.example.com",
    kerberosKeytab: "~/alice.keytab",
    kerberosConfig: "/etc/other.conf",
  };

  it("sends no username, no password but a principal's, and a krb5.conf only where no KDC is named", () => {
    const saved = savedOf(kerberos, engines);
    const server = saved.source?.case === "fields" ? saved.source.value.target : undefined;
    expect(server?.case === "server" && server.value).toMatchObject({
      username: "",
      password: "",
      kerberos: {
        credentials: KerberosCredentials.KEYTAB,
        principal: "alice@EXAMPLE.COM",
        kdc: "kdc.example.com",
        keytab: "~/alice.keytab",
        config: "",
      },
    });
    expect(saved.passwordStore).toBe(PasswordStore.UNSPECIFIED);
  });

  it("keeps a principal's password where the store says, and a keytab for keytab credentials alone", () => {
    const byPassword = { ...kerberos, kerberosCredentials: KerberosCredentials.PASSWORD };
    expect(takesPassword(byPassword)).toBe(true);
    const saved = savedOf(byPassword, engines);
    const server = saved.source?.case === "fields" ? saved.source.value.target : undefined;
    expect(server?.case === "server" && server.value).toMatchObject({
      password: "secret",
      kerberos: { keytab: "" },
    });
    expect(saved.passwordStore).toBe(PasswordStore.KEYRING);
    expect(
      takesPassword({ ...kerberos, kerberosCredentials: KerberosCredentials.TICKET_CACHE }),
    ).toBe(false);
  });

  it("keeps the username where the engine's sign-in names a user too", () => {
    const saved = savedOf(withEngine(kerberos, Engine.POSTGRESQL, engines), engines);
    const server = saved.source?.case === "fields" ? saved.source.value.target : undefined;
    expect(server?.case === "server" && server.value).toMatchObject({
      username: "typed before",
      password: "",
    });
    expect(
      draftOf(create(SavedConnectionSchema, { ...saved, engine: Engine.POSTGRESQL }), engines),
    ).toMatchObject({ kerberos: true, username: "typed before" });
  });

  it("reads back as it was saved", () => {
    const saved = create(SavedConnectionSchema, {
      ...savedOf(kerberos, engines),
      engine: Engine.ORACLE,
    });
    expect(draftOf(saved, engines)).toMatchObject({
      kerberos: true,
      kerberosCredentials: KerberosCredentials.KEYTAB,
      kerberosPrincipal: "alice@EXAMPLE.COM",
      kerberosKdc: "kdc.example.com",
      kerberosKeytab: "~/alice.keytab",
      username: "",
    });
  });

  it("goes when the picker moves to an engine that takes none", () => {
    expect(withEngine(kerberos, Engine.MYSQL, engines).kerberos).toBe(false);
  });

  it("is offered over a protocol that takes it alone, and goes when the protocol moves to one that does not", () => {
    expect(kerberosOver(clickhouse, "")).toBe(false);
    expect(kerberosOver(clickhouse, "native")).toBe(false);
    expect(kerberosOver(clickhouse, "http")).toBe(true);
    expect(kerberosOver(traitsOf(engines, Engine.ORACLE), "")).toBe(true);
    expect(kerberosOver(traitsOf(engines, Engine.MYSQL), "")).toBe(false);
    const withClickHouse = [...engines, clickhouse];
    expect(withEngine(kerberos, Engine.CLICKHOUSE, withClickHouse).kerberos).toBe(false);
    const http = {
      ...withPort(kerberos, { protocol: "http" }, clickhouse),
      engine: Engine.CLICKHOUSE,
    };
    expect(http.kerberos).toBe(true);
    expect(withPort(http, { tlsMode: "verify" }, clickhouse).kerberos).toBe(true);
    expect(withPort(http, { protocol: "native" }, clickhouse).kerberos).toBe(false);
  });

  it("names the server's principal from the host where the engine derives it, and keeps an override", () => {
    const sqlserver = traitsOf(engines, Engine.SQLSERVER)!;
    const draft = withEngine(kerberos, Engine.SQLSERVER, engines);
    expect(derivedPrincipal(sqlserver, draft)).toBe("MSSQLSvc/oracle.example.com:1433");
    expect(derivedPrincipal(sqlserver, { ...draft, host: "", port: "" })).toBe(
      "MSSQLSvc/<host>:1433",
    );
    const named = { ...draft, kerberosServicePrincipal: "MSSQLSvc/db.example.com:1433" };
    const saved = create(SavedConnectionSchema, {
      ...savedOf(named, engines),
      engine: Engine.SQLSERVER,
    });
    expect(draftOf(saved, engines).kerberosServicePrincipal).toBe("MSSQLSvc/db.example.com:1433");
  });

  it("drops an override when the picker moves to an engine whose server names its own", () => {
    const named = {
      ...withEngine(kerberos, Engine.SQLSERVER, engines),
      kerberosServicePrincipal: "MSSQLSvc/db.example.com:1433",
    };
    expect(withEngine(named, Engine.ORACLE, engines).kerberosServicePrincipal).toBe("");
  });
});

describe("a protocol", () => {
  const withClickHouse = [...engines, clickhouse];
  const start = withEngine(newDraft(withClickHouse, false), Engine.CLICKHOUSE, withClickHouse);

  it("moves a port that was the default to the protocol's and the TLS mode's", () => {
    expect(start.port).toBe("9000");
    const http = withPort(start, { protocol: "http" }, clickhouse);
    expect(http.port).toBe("8123");
    const https = withPort(http, { tlsMode: "verify" }, clickhouse);
    expect(https.port).toBe("8443");
    const native = withPort(https, { protocol: "native" }, clickhouse);
    expect(native.port).toBe("9440");
    expect(withPort(native, { tlsMode: "disable" }, clickhouse).port).toBe("9000");
    expect(withPort(native, { tlsMode: "" }, clickhouse).port).toBe("9000");
  });

  it("keeps a port that was typed", () => {
    const typed = { ...start, port: "18123" };
    expect(withPort(typed, { protocol: "http" }, clickhouse)).toMatchObject({
      protocol: "http",
      port: "18123",
    });
  });

  it("leaves the port alone on an engine with one", () => {
    const postgres = newDraft(engines, false);
    expect(withPort(postgres, { tlsMode: "require" }, engines[0]).port).toBe("5432");
  });

  it("is saved with the fields and read back", () => {
    const http = withPort(start, { protocol: "http" }, clickhouse);
    const saved = create(SavedConnectionSchema, savedOf(http, withClickHouse));
    const target = saved.source.case === "fields" ? saved.source.value.target : undefined;
    expect(target?.case === "server" && target.value.protocol).toBe("http");
    expect(draftOf(saved, withClickHouse)).toMatchObject({ protocol: "http", port: "8123" });
  });

  it("goes when the picker moves", () => {
    const http = withPort(start, { protocol: "http" }, clickhouse);
    expect(withEngine(http, Engine.MYSQL, withClickHouse)).toMatchObject({
      protocol: "",
      port: "3306",
    });
  });
});

describe("a TLS port", () => {
  const trino = traitsOf(engines, Engine.TRINO);
  const start = withEngine(newDraft(engines, false), Engine.TRINO, engines);

  it("moves a port that was the default to the engine's TLS port, and back", () => {
    expect(start.port).toBe("8080");
    const https = withPort(start, { tlsMode: "verify" }, trino);
    expect(https.port).toBe("8443");
    expect(withPort(https, { tlsMode: "require" }, trino).port).toBe("8443");
    expect(withPort(https, { tlsMode: "disable" }, trino).port).toBe("8080");
    expect(withPort(https, { tlsMode: "" }, trino).port).toBe("8080");
  });

  it("keeps a port that was typed", () => {
    expect(withPort({ ...start, port: "8099" }, { tlsMode: "verify" }, trino).port).toBe("8099");
  });

  it("gives way to a protocol's ports", () => {
    const withClickHouse = [...engines, clickhouse];
    const native = withEngine(newDraft(withClickHouse, false), Engine.CLICKHOUSE, withClickHouse);
    const both = { ...clickhouse, tlsPort: 9999 };
    expect(withPort(native, { tlsMode: "verify" }, both).port).toBe("9440");
  });
});

describe("an AI login", () => {
  const unguarded = {
    ...newDraft(engines, true),
    name: "mssql",
    engine: unenforced,
    username: "owner",
  };

  it("guards read-only access on an engine that cannot enforce it", () => {
    const on = withAILogin(unguarded, true, engines);
    expect(guarded(unguarded, engines)).toBe(false);
    expect(guarded(on, engines)).toBe(true);
    const offered = withAILogin({ ...on, mcpAccess: McpAccess.READ_ONLY }, false, engines);
    expect(offered.mcpAccess).toBe(McpAccess.UNSPECIFIED);
  });

  it("is sent with its own store, and a command as its arguments", () => {
    const draft = {
      ...withAILogin(unguarded, true, engines),
      aiUsername: " dbselect_ai ",
      aiPassword: "p",
      aiPasswordStore: PasswordStore.KEYRING,
    };
    expect(savedOf(draft, engines).mcpLogin).toEqual({
      username: "dbselect_ai",
      password: "p",
      passwordStore: PasswordStore.KEYRING,
      passwordCommand: [],
    });
    const command = {
      ...draft,
      aiPasswordStore: PasswordStore.COMMAND,
      aiPasswordCommand: "op read x",
    };
    expect(savedOf(command, engines).mcpLogin).toEqual({
      username: "dbselect_ai",
      password: "",
      passwordStore: PasswordStore.COMMAND,
      passwordCommand: ["op", "read", "x"],
    });
  });

  it("is not sent from a URL or for a file", () => {
    const on = withAILogin(unguarded, true, engines);
    expect(loginable({ ...on, source: "url" }, engines)).toBe(false);
    expect(
      savedOf({ ...on, source: "url", url: "sqlserver://h" }, engines).mcpLogin,
    ).toBeUndefined();
    const file = withEngine(on, Engine.SQLITE, engines);
    expect(file.aiLogin).toBe(false);
    expect(savedOf(file, engines).mcpLogin).toBeUndefined();
  });

  it("is read back from a saved connection", () => {
    const saved = create(SavedConnectionSchema, {
      name: "mssql",
      engine: unenforced,
      source: {
        case: "fields",
        value: {
          engine: unenforced,
          target: { case: "server", value: { host: "h", username: "owner" } },
        },
      },
      mcpAccess: McpAccess.READ_ONLY,
      mcpLogin: { username: "dbselect_ai", password: "p", passwordStore: PasswordStore.KEYRING },
    });
    const draft = draftOf(saved, engines);
    expect([draft.aiLogin, draft.aiUsername, draft.aiPassword, draft.aiPasswordStore]).toEqual([
      true,
      "dbselect_ai",
      "p",
      PasswordStore.KEYRING,
    ]);
    expect(draft.mcpAccess).toBe(McpAccess.READ_ONLY);
    expect(connectOf(draft, engines)).not.toHaveProperty("mcpLogin");
  });
});

/** serverOf is the server a draft saves. */
function serverOf(draft: Draft) {
  const saved = create(SavedConnectionSchema, savedOf(draft, engines));
  if (saved.source.case !== "fields" || saved.source.value.target.case !== "server") {
    return undefined;
  }
  return saved.source.value.target.value;
}

describe("DynamoDB's region and sign-in", () => {
  const local = create(SavedConnectionSchema, {
    name: "local",
    engine: Engine.DYNAMODB,
    source: {
      case: "fields",
      value: {
        engine: Engine.DYNAMODB,
        target: {
          case: "server",
          value: {
            host: "localhost",
            port: 8000,
            username: "AKIA",
            password: "secret",
            tlsMode: "disable",
            aws: { region: "us-east-1" },
          },
        },
      },
    },
  });

  it("reads an access key and an endpoint and saves them as they were read", () => {
    const draft = draftOf(local, engines);
    expect(draft).toMatchObject({ awsSignIn: "key", awsRegion: "us-east-1", host: "localhost" });
    expect(takesPassword(draft)).toBe(true);
    expect(serverOf(draft)).toMatchObject({
      host: "localhost",
      port: 8000,
      database: "",
      username: "AKIA",
      password: "secret",
      tlsMode: "disable",
      aws: { region: "us-east-1", profile: "", sessionToken: "" },
    });
  });

  it("signs in by a profile with no key, and sends no port without a host", () => {
    const draft = {
      ...draftOf(local, engines),
      awsSignIn: "profile" as const,
      awsProfile: "work",
      host: "",
      port: "8000",
    };
    expect(takesPassword(draft)).toBe(false);
    expect(serverOf(draft)).toMatchObject({
      host: "",
      port: 0,
      username: "",
      password: "",
      aws: { region: "us-east-1", profile: "work" },
    });
  });

  it("opens AWS's own endpoint when picked, and a host again when left", () => {
    const picked = withEngine(newDraft(engines, false), Engine.DYNAMODB, engines);
    expect(picked).toMatchObject({ host: "", port: "" });
    expect(withEngine(picked, Engine.POSTGRESQL, engines)).toMatchObject({
      host: "localhost",
      port: "5432",
    });
  });

  it("sends a session token beside a key on Connect once", () => {
    const draft = { ...draftOf(local, engines), awsSessionToken: " tok " };
    const req = connectOf(draft, engines);
    expect(req.source?.case === "fields" && req.source.value.target).toMatchObject({
      case: "server",
      value: { aws: { sessionToken: "tok" } },
    });
  });
});

describe("Oracle's TNS alias and wallet", () => {
  const prod = create(SavedConnectionSchema, {
    name: "prod",
    engine: Engine.ORACLE,
    source: {
      case: "fields",
      value: {
        engine: Engine.ORACLE,
        target: {
          case: "server",
          value: {
            username: "admin",
            tlsMode: "verify",
            oracle: { tnsAlias: "prod_high", wallet: "~/wallets/prod" },
          },
        },
      },
    },
  });
  const tcps = create(TnsAliasSchema, { name: "prod_high", host: "adb", port: 1522, tls: true });
  const tcp = create(TnsAliasSchema, { name: "local", host: "db", port: 1521 });

  it("is read as an alias and saved as it was read, with no host", () => {
    const draft = draftOf(prod, engines);
    expect(draft).toMatchObject({ tns: true, tnsAlias: "prod_high", wallet: "~/wallets/prod" });
    expect(serverOf(draft)).toMatchObject({
      host: "",
      port: 0,
      database: "",
      username: "admin",
      tlsMode: "verify",
      oracle: { tnsAlias: "prod_high", tnsAdmin: "", wallet: "~/wallets/prod" },
    });
  });

  it("sends the host's fields and the wallet once the host is chosen again", () => {
    const draft = {
      ...draftOf(prod, engines),
      tns: false,
      host: "db",
      port: "2484",
      database: "FREEPDB1",
    };
    expect(serverOf(draft)).toMatchObject({
      host: "db",
      port: 2484,
      database: "FREEPDB1",
      oracle: { tnsAlias: "", tnsAdmin: "", wallet: "~/wallets/prod" },
    });
  });

  it("takes the TLS mode its alias needs", () => {
    const draft = newDraft(engines, false);
    expect(withAlias({ ...draft, tlsMode: "" }, tcps).tlsMode).toBe("verify");
    expect(withAlias({ ...draft, tlsMode: "require" }, tcps).tlsMode).toBe("require");
    expect(withAlias({ ...draft, tlsMode: "verify" }, tcp)).toMatchObject({
      tnsAlias: "local",
      tlsMode: "",
    });
  });

  it("goes when the picker leaves Oracle", () => {
    const moved = withEngine(draftOf(prod, engines), Engine.POSTGRESQL, engines);
    expect(moved).toMatchObject({ tns: false, wallet: "" });
    expect(serverOf(moved)?.oracle).toBeUndefined();
  });
});

describe("a JWT and a client certificate", () => {
  const trino = create(SavedConnectionSchema, {
    name: "lake",
    engine: Engine.TRINO,
    passwordStore: PasswordStore.KEYRING,
    source: {
      case: "fields",
      value: {
        engine: Engine.TRINO,
        target: {
          case: "server",
          value: {
            host: "trino.example.com",
            port: 8443,
            database: "hive",
            username: "",
            tlsMode: "verify",
            password: "eyJ.token",
            jwt: true,
            clientCertificate: { certificate: "~/certs/me.pem", key: "~/certs/me.key" },
          },
        },
      },
    },
  });

  it("is read back and saved as it was read, the token as the password", () => {
    const draft = draftOf(trino, engines);
    expect(draft).toMatchObject({
      jwt: true,
      password: "eyJ.token",
      clientCertificate: "~/certs/me.pem",
      clientKey: "~/certs/me.key",
    });
    expect(takesPassword(draft)).toBe(true);
    const saved = create(SavedConnectionSchema, savedOf(draft, engines));
    expect(saved.source).toEqual(trino.source);
    expect(saved.passwordStore).toBe(PasswordStore.KEYRING);
  });

  it("sends a certificate under TLS alone, its paths trimmed", () => {
    const draft = { ...draftOf(trino, engines), clientCertificate: " ~/certs/me.pem " };
    expect(serverOf(draft)?.clientCertificate).toMatchObject({ certificate: "~/certs/me.pem" });
    expect(serverOf({ ...draft, tlsMode: "disable" })?.clientCertificate).toBeUndefined();
    expect(serverOf({ ...draft, tlsMode: "" })?.clientCertificate).toBeUndefined();
    expect(
      serverOf({ ...draft, clientCertificate: "", clientKey: " " })?.clientCertificate,
    ).toBeUndefined();
  });

  it("sends no JWT beside Kerberos", () => {
    const draft = { ...draftOf(trino, engines), kerberos: true };
    expect(serverOf(draft)?.jwt).toBe(false);
  });

  it("goes when the picker moves to an engine that takes neither", () => {
    const moved = withEngine(draftOf(trino, engines), Engine.ORACLE, engines);
    expect(moved.jwt).toBe(false);
    const server = serverOf({ ...moved, tlsMode: "verify" });
    expect(server?.jwt).toBe(false);
    expect(server?.clientCertificate).toBeUndefined();
  });
});

describe("an API key", () => {
  const search = create(SavedConnectionSchema, {
    name: "logs",
    engine: Engine.ELASTICSEARCH,
    passwordStore: PasswordStore.KEYRING,
    source: {
      case: "fields",
      value: {
        engine: Engine.ELASTICSEARCH,
        target: {
          case: "server",
          value: {
            host: "es.example.com",
            port: 9243,
            database: "",
            username: "",
            tlsMode: "verify",
            password: "aWQ6a2V5",
            apiKey: true,
          },
        },
      },
    },
  });

  it("is read back and saved as it was read, the key as the password", () => {
    const draft = draftOf(search, engines);
    expect(draft).toMatchObject({ apiKey: true, password: "aWQ6a2V5" });
    const saved = create(SavedConnectionSchema, savedOf(draft, engines));
    expect(saved.source).toEqual(search.source);
  });

  it("sends no username beside it", () => {
    const draft = { ...draftOf(search, engines), username: "elastic" };
    expect(serverOf(draft)?.username).toBe("");
    expect(serverOf({ ...draft, apiKey: false })?.username).toBe("elastic");
  });

  it("goes when the picker moves to an engine that takes none", () => {
    const moved = withEngine(draftOf(search, engines), Engine.TRINO, engines);
    expect(moved.apiKey).toBe(false);
    expect(serverOf(moved)?.apiKey).toBe(false);
  });
});

describe("an Elastic Cloud ID", () => {
  const id = (domain: string) => `prod:${btoa(domain)}`;

  it("names its Elasticsearch under its domain, on 443", () => {
    expect(cloudTarget(id("us-east-1.aws.found.io$abc123$def456"))).toEqual({
      host: "abc123.us-east-1.aws.found.io",
      port: "443",
    });
  });

  it("takes a port from the domain or from the id", () => {
    expect(cloudTarget(id("eu.gcp.cloud.es.io:9243$abc$def"))?.port).toBe("9243");
    expect(cloudTarget(id("eu.gcp.cloud.es.io$abc:9244$def"))).toEqual({
      host: "abc.eu.gcp.cloud.es.io",
      port: "9244",
    });
  });

  it("keeps a deployment's name with a colon", () => {
    expect(cloudTarget(`my:prod:${btoa("eu.io$abc$def")}`)?.host).toBe("abc.eu.io");
  });

  it("is no host as typed", () => {
    for (const text of [
      "localhost",
      "localhost:9200",
      "es.example.com:443",
      "prod:",
      `x:${btoa("no-dollar")}`,
    ]) {
      expect(cloudTarget(text)).toBeNull();
    }
  });
});

describe("a connection pooler", () => {
  const fields = (host: string, port: string): Draft => ({
    ...newDraft(engines, false),
    host,
    port,
  });
  const url = (text: string): Draft => ({ ...newDraft(engines, false), source: "url", url: text });

  it.each([
    [fields("aws-0-us-east-1.pooler.supabase.com", "6543"), "Supabase's pooler on port 6543"],
    [fields("db.abcdefghijklmnop.supabase.co", "6543"), "Supabase's pooler on port 6543"],
    [fields("AWS-0-us-east-1.pooler.supabase.com", "5432"), ""],
    [fields("db.abcdefghijklmnop.supabase.co", "5432"), ""],
    [
      fields("ep-cool-darkness-123456-pooler.us-east-2.aws.neon.tech", "5432"),
      "a pooled host, as Neon names one",
    ],
    [fields("ep-cool-darkness-123456.us-east-2.aws.neon.tech", "5432"), ""],
    [
      url("postgresql://postgres.abc:pw@aws-0-eu-west-2.pooler.supabase.com:6543/postgres"),
      "Supabase's pooler on port 6543",
    ],
    [
      url("postgres://me@ep-x-pooler.eu-central-1.aws.neon.tech/app?sslmode=require"),
      "a pooled host, as Neon names one",
    ],
    [
      url("host=aws-0-us-east-1.pooler.supabase.com port=6543 dbname=postgres"),
      "Supabase's pooler on port 6543",
    ],
    [url("host=localhost port=6543"), ""],
  ])("%o is %s", (draft, want) => {
    expect(knownPooler(draft)).toBe(want);
  });

  it("turns on when the host names a known one, with no read-only session", () => {
    const prev = { ...fields("localhost", "5432"), readOnly: true };
    const next = withTarget(prev, { ...prev, host: "ep-x-pooler.aws.neon.tech" }, engines);
    expect(next).toMatchObject({ pooler: true, readOnly: false });
  });

  it("stays off once turned off while the host names the same", () => {
    const off = withPooler(fields("aws-0-us-east-1.pooler.supabase.com", "6543"), false, engines);
    expect(withTarget(off, { ...off, database: "app" }, engines).pooler).toBe(false);
  });

  it("is sent saved and once, and read back", () => {
    const draft = { ...withPooler(newDraft(engines, false), true, engines), name: "pooled" };
    expect(savedOf(draft, engines).pooler).toBe(true);
    expect(connectOf(draft, engines).pooler).toBe(true);
    const saved = create(SavedConnectionSchema, {
      name: "pooled",
      engine: Engine.POSTGRESQL,
      pooler: true,
    });
    expect(draftOf(saved, engines).pooler).toBe(true);
  });

  it("goes when the picker moves to an engine that takes none", () => {
    const draft = withPooler(newDraft(engines, false), true, engines);
    expect(withEngine(draft, Engine.MYSQL, engines).pooler).toBe(false);
    expect(savedOf({ ...draft, engine: Engine.MYSQL }, engines).pooler).toBe(false);
  });
});

describe("a striped backup", () => {
  const files = [create(EngineTraitsSchema, { engine: Engine.FILES, files: true })];

  it("keeps each of its paths, its certificate with the first", () => {
    const given = [
      { path: "/b/shop_1.bak", backup: { certificate: "/b/shop.cer" } },
      { path: "/b/shop_2.bak" },
    ];
    const target = { case: "files" as const, value: { files: given } };
    const saved = create(SavedConnectionSchema, {
      name: "shop",
      engine: Engine.FILES,
      source: { case: "fields", value: { engine: Engine.FILES, target } },
    });
    const draft = draftOf(saved, files);
    expect(draft).toMatchObject({ dump: true, files: "/b/shop_1.bak\n/b/shop_2.bak" });
    const sent = savedOf(draft, files).source;
    expect(sent).toMatchObject({ case: "fields", value: { target } });
    expect(sent).not.toHaveProperty("value.target.value.files.1.backup.certificate");
  });
});
