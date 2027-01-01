import type { DataFile } from "~/gen/dbselect/v1/files_pb";
import {
  Capability,
  Engine,
  KerberosCredentials,
  McpAccess,
  PasswordStore,
  type EngineTraits,
  type TnsAlias,
} from "~/gen/dbselect/v1/connection_pb";
import { supports } from "~/lib/engine";
import { aiReadOnly, allowedAccess } from "~/lib/mcp";

/** Layout is how a data file is read, as whichever kind it is. */
type Layout = Pick<DataFile, "csv" | "json" | "workbook" | "dbf" | "added">;

/** Draft is the connection form's state: every field as its control holds it. */
export interface Draft {
  name: string;
  engine: Engine;
  /** source is what the form sends: its fields, or a URL that names its own engine. */
  source: "fields" | "url";
  host: string;
  port: string;
  database: string;
  username: string;
  password: string;
  /** passwordStore is where a saved connection keeps its password, or the URL that holds one. */
  passwordStore: PasswordStore;
  /** passwordCommand is the command that prints the password, as one line: the command store's. */
  passwordCommand: string;
  tlsMode: string;
  /** protocol is one of the engine's protocols, on an engine with more than one: empty is its first. */
  protocol: string;
  file: string;
  /** files are a connection to data files' paths, one a line, and layouts how each is read, by its path as typed. */
  files: string;
  layouts: Record<string, Layout>;
  /** backupSet, certificate, and privateKey are how a SQL Server backup is read, the last two files' paths. */
  backupSet: number;
  certificate: string;
  privateKey: string;
  /** dump says that files is one path, of a database dump's file or folder, or of a SQL Server backup. */
  dump: boolean;
  url: string;
  readOnly: boolean;
  /** confirmWrites asks before anything that may write runs on the connection from the app's window. */
  confirmWrites: boolean;
  /** kind is a word for what the connection opens, which a file of the folder names: empty for none. */
  kind: string;
  /** color marks every window of the connection: "#rrggbb", or empty for none. */
  color: string;
  /** pooler reaches the server through a connection pooler in transaction mode, on an engine whose traits take one. */
  pooler: boolean;
  /** mcpAccess is what an AI client may do with the connection once it is saved. */
  mcpAccess: McpAccess;
  /** aiLogin signs an AI client in by a login of its own, on a server's fields: the ai fields below. */
  aiLogin: boolean;
  aiUsername: string;
  aiPassword: string;
  aiPasswordStore: PasswordStore;
  aiPasswordCommand: string;
  ssh: boolean;
  sshHost: string;
  sshPort: string;
  sshUser: string;
  /** sshJump is the jump hosts before the SSH host, first first, as one comma-separated line. */
  sshJump: string;
  /** sshSignIn is how every hop signs in: the agent's keys, the key file below alone, or the password below alone. */
  sshSignIn: "agent" | "key" | "password";
  sshKeyFile: string;
  sshPassphrase: string;
  /** sshPassphraseStore is where a saved connection keeps the key file's passphrase. */
  sshPassphraseStore: PasswordStore;
  /** sshPassphraseCommand is the command that prints the passphrase, as one line: the command store's. */
  sshPassphraseCommand: string;
  sshPassword: string;
  /** sshPasswordStore is where a saved connection keeps the SSH password. */
  sshPasswordStore: PasswordStore;
  /** sshPasswordCommand is the command that prints the SSH password, as one line: the command store's. */
  sshPasswordCommand: string;
  /** kerberos signs in with Kerberos in place of the username, on an engine whose traits take it. */
  kerberos: boolean;
  kerberosCredentials: KerberosCredentials;
  kerberosPrincipal: string;
  kerberosRealm: string;
  kerberosKdc: string;
  kerberosKeytab: string;
  kerberosConfig: string;
  /** kerberosServicePrincipal overrides the server's principal the engine derives, where its traits name one. */
  kerberosServicePrincipal: string;
  /** tns connects Oracle by a TNS alias of a tnsnames.ora in place of the host, port, and service. */
  tns: boolean;
  tnsAlias: string;
  /** tnsAdmin is the tnsnames.ora's directory: empty is the wallet's, else TNS_ADMIN's. */
  tnsAdmin: string;
  /** wallet is an auto-login wallet's directory, Oracle's, beside the host or the alias. */
  wallet: string;
  /** jwt signs in with the password as a JSON Web Token, on an engine whose traits take one. */
  jwt: boolean;
  /** apiKey signs in with the password as an API key, on an engine whose traits take one. */
  apiKey: boolean;
  /** clientCertificate and clientKey are PEM files' paths, presented under TLS where the engine's traits take one. */
  clientCertificate: string;
  clientKey: string;
  /** awsSignIn is how a DynamoDB connection signs in: an access key, its ID the username and its secret the password, or a profile. */
  awsSignIn: "key" | "profile";
  /** awsRegion is DynamoDB's region: empty takes the profile's. */
  awsRegion: string;
  /** awsProfile names a profile of the AWS CLI's files: empty is AWS_PROFILE's, else default. */
  awsProfile: string;
  /** awsSessionToken goes beside a temporary access key, on Connect once alone. */
  awsSessionToken: string;
}

/** keyed reports a draft that signs in by an API key, which names its own user: the password is the key. */
export function keyed(draft: Draft, traits: EngineTraits | undefined): boolean {
  return draft.apiKey && (traits?.apiKey ?? false);
}

/**
 * cloudTarget reads an Elastic Cloud ID, a deployment's name, a colon, and base64 of its domain and its
 * Elasticsearch's id joined by $, into the host and port it names: the id under the domain, on 443 unless either
 * names a port. Null is text that is no Cloud ID: a host as typed.
 */
export function cloudTarget(text: string): { host: string; port: string } | null {
  const colon = text.lastIndexOf(":");
  if (colon < 1) {
    return null;
  }
  let decoded: string;
  try {
    decoded = atob(text.slice(colon + 1).trim());
  } catch {
    return null;
  }
  const [domain = "", id = ""] = decoded.split("$");
  if (!domain || !id || /[^\w.:-]/.test(domain + id)) {
    return null;
  }
  const [host, domainPort] = domain.split(":");
  const [cluster, idPort] = id.split(":");
  return { host: `${cluster}.${host}`, port: idPort || domainPort || "443" };
}

/**
 * takesPassword reports a draft whose sign-in a password proves: the database's, a Kerberos principal's, or an AWS
 * access key's secret.
 */
export function takesPassword(draft: Draft): boolean {
  if (draft.engine === Engine.DYNAMODB) {
    return draft.awsSignIn === "key";
  }
  return !draft.kerberos || draft.kerberosCredentials === KerberosCredentials.PASSWORD;
}

/** traitsOf is what the server says of the engine: what its form takes and what it supports. */
export function traitsOf(engines: EngineTraits[], engine: Engine): EngineTraits | undefined {
  return engines.find((t) => t.engine === engine);
}

/** holdsReadOnly reports an engine whose database holds a session read-only: the Read-only switch. */
export function holdsReadOnly(engines: EngineTraits[], engine: Engine): boolean {
  return supports(traitsOf(engines, engine), Capability.READ_ONLY_SESSION);
}

/** choices are the picker's engines. One a request reaches through another's, as MariaDB through MySQL's, is not one. */
export function choices(engines: EngineTraits[]): EngineTraits[] {
  return engines.filter((t) => t.requestedAs === Engine.UNSPECIFIED);
}

/** choiceOf is the picker's entry for an engine. */
export function choiceOf(engines: EngineTraits[], engine: Engine): Engine {
  const requestedAs = traitsOf(engines, engine)?.requestedAs ?? Engine.UNSPECIFIED;
  return requestedAs === Engine.UNSPECIFIED ? engine : requestedAs;
}

/** newDraft is an empty form. Its password goes to the keyring on a machine that has one, the config file otherwise. */
export function newDraft(engines: EngineTraits[], keyring: boolean): Draft {
  const first = choices(engines)[0];
  return {
    name: "",
    engine: first?.engine ?? Engine.POSTGRESQL,
    source: "fields",
    host: "localhost",
    port: String(first?.defaultPort ?? ""),
    database: "",
    username: "",
    password: "",
    passwordStore: keyring ? PasswordStore.KEYRING : PasswordStore.UNSPECIFIED,
    passwordCommand: "",
    tlsMode: "",
    protocol: "",
    file: "",
    files: "",
    layouts: {},
    backupSet: 0,
    certificate: "",
    privateKey: "",
    dump: false,
    url: "",
    readOnly: false,
    confirmWrites: false,
    kind: "",
    color: "",
    pooler: false,
    mcpAccess: McpAccess.UNSPECIFIED,
    aiLogin: false,
    aiUsername: "",
    aiPassword: "",
    aiPasswordStore: keyring ? PasswordStore.KEYRING : PasswordStore.UNSPECIFIED,
    aiPasswordCommand: "",
    ssh: false,
    sshHost: "",
    sshPort: "",
    sshUser: "",
    sshJump: "",
    sshSignIn: "agent",
    sshKeyFile: "",
    sshPassphrase: "",
    sshPassphraseStore: keyring ? PasswordStore.KEYRING : PasswordStore.UNSPECIFIED,
    sshPassphraseCommand: "",
    sshPassword: "",
    sshPasswordStore: keyring ? PasswordStore.KEYRING : PasswordStore.UNSPECIFIED,
    sshPasswordCommand: "",
    kerberos: false,
    kerberosCredentials: KerberosCredentials.TICKET_CACHE,
    kerberosPrincipal: "",
    kerberosRealm: "",
    kerberosKdc: "",
    kerberosKeytab: "",
    kerberosConfig: "",
    kerberosServicePrincipal: "",
    tns: false,
    tnsAlias: "",
    tnsAdmin: "",
    wallet: "",
    jwt: false,
    apiKey: false,
    clientCertificate: "",
    clientKey: "",
    awsSignIn: "key",
    awsRegion: "",
    awsProfile: "",
    awsSessionToken: "",
  };
}

/** loginable reports a draft that may take an AI login: a server's fields, not a URL or a file. */
export function loginable(draft: Draft, engines: EngineTraits[]): boolean {
  return draft.source === "fields" && !traitsOf(engines, draft.engine)?.file;
}

/** guarded reports a draft whose read-only AI access stands: an engine that enforces it, or an AI login. */
export function guarded(draft: Draft, engines: EngineTraits[]): boolean {
  return aiReadOnly(engines, draft.engine) || (draft.aiLogin && loginable(draft, engines));
}

/** accessible is the draft with its AI access taken down to the most the connection may have. */
function accessible(draft: Draft, engines: EngineTraits[]): Draft {
  return {
    ...draft,
    mcpAccess: allowedAccess(draft.mcpAccess, draft.readOnly, guarded(draft, engines)),
  };
}

/** withAILogin is the draft after the AI login switch moves: read-only access goes with an unguarded login. */
export function withAILogin(draft: Draft, aiLogin: boolean, engines: EngineTraits[]): Draft {
  return accessible({ ...draft, aiLogin }, engines);
}

/** derivedPrincipal is the server's principal the engine names from the draft's host and port. */
export function derivedPrincipal(traits: EngineTraits, draft: Draft): string {
  return traits.kerberosServicePrincipal
    .replaceAll("<host>", draft.host || "<host>")
    .replaceAll(
      "<port>",
      draft.port || String(defaultPortOf(traits, draft.protocol, draft.tlsMode)),
    );
}

/**
 * withAlias is the draft after an alias is picked: the TLS mode its descriptor needs, TCPS verified unless it was
 * chosen unverified.
 */
export function withAlias(draft: Draft, alias: TnsAlias): Draft {
  if (!alias.tls) {
    return { ...draft, tnsAlias: alias.name, tlsMode: "" };
  }
  return {
    ...draft,
    tnsAlias: alias.name,
    tlsMode: draft.tlsMode === "require" ? "require" : "verify",
  };
}

/** protocolOf is the one of the engine's protocols a draft names, its first where it names none. */
function protocolOf(traits: EngineTraits | undefined, protocol: string) {
  return traits?.protocols.find((p) => protocol === "" || p.name === protocol);
}

/** kerberosOver reports an engine that signs in with Kerberos over the protocol: any, where it has one. */
export function kerberosOver(traits: EngineTraits | undefined, protocol: string): boolean {
  return (
    (traits?.kerberos ?? false) &&
    (traits?.protocols.length === 0 || (protocolOf(traits, protocol)?.kerberos ?? false))
  );
}

/** encrypted reports a TLS mode chosen that is not the engine's first, which is none. */
function encrypted(traits: EngineTraits | undefined, tlsMode: string): boolean {
  return tlsMode !== "" && tlsMode !== traits?.tlsModes[0];
}

/** certifies reports a draft that presents a client certificate's fields: an engine that takes one, under TLS. */
export function certifies(draft: Draft, traits: EngineTraits | undefined): boolean {
  return (traits?.clientCertificate ?? false) && encrypted(traits, draft.tlsMode);
}

/**
 * defaultPortOf is the port a server is reached on where none is typed: its protocol's where the engine has
 * protocols, else the engine's, under a TLS mode but the engine's first its TLS port.
 */
function defaultPortOf(
  traits: EngineTraits | undefined,
  protocol: string,
  tlsMode: string,
): number {
  const ports = protocolOf(traits, protocol) ?? traits;
  const tlsPort = ports?.tlsPort ?? 0;
  return encrypted(traits, tlsMode) && tlsPort !== 0 ? tlsPort : (ports?.defaultPort ?? 0);
}

/**
 * withPort is the draft after its protocol or TLS mode moves: a port that was the last default takes the new one, and
 * a Kerberos sign-in goes where the new protocol takes none.
 */
export function withPort(
  draft: Draft,
  patch: Partial<Pick<Draft, "protocol" | "tlsMode">>,
  traits: EngineTraits | undefined,
): Draft {
  const next = {
    ...draft,
    ...patch,
    kerberos: draft.kerberos && kerberosOver(traits, patch.protocol ?? draft.protocol),
  };
  if (draft.port !== String(defaultPortOf(traits, draft.protocol, draft.tlsMode))) {
    return next;
  }
  return { ...next, port: String(defaultPortOf(traits, next.protocol, next.tlsMode)) };
}

/**
 * withEngine is the draft after the picker moves: the engine's own port, no TLS mode or protocol of the last one,
 * and no read-only session or AI read-only where the engine's database cannot hold it.
 */
export function withEngine(draft: Draft, engine: Engine, engines: EngineTraits[]): Draft {
  const traits = traitsOf(engines, engine);
  // DynamoDB's host is an endpoint, AWS's own where it is empty.
  const dynamo = engine === Engine.DYNAMODB;
  // A tunnel's server is not one that holds a file, nor the other way around.
  const alike =
    !traits?.filePassword &&
    (traits?.file ?? false) === (traitsOf(engines, draft.engine)?.file ?? false);
  const host = dynamo
    ? ""
    : draft.engine === Engine.DYNAMODB && draft.host === ""
      ? "localhost"
      : draft.host;
  return accessible(
    {
      ...draft,
      engine,
      dump: false,
      backupSet: 0,
      certificate: "",
      privateKey: "",
      host,
      port: dynamo ? "" : String(traits?.defaultPort ?? ""),
      tlsMode: "",
      protocol: "",
      source: traits?.file ? "fields" : draft.source,
      ssh: draft.ssh && alike,
      kerberos: draft.kerberos && kerberosOver(traits, ""),
      jwt: draft.jwt && (traits?.jwt ?? false),
      apiKey: draft.apiKey && (traits?.apiKey ?? false),
      kerberosServicePrincipal: traits?.kerberosServicePrincipal
        ? draft.kerberosServicePrincipal
        : "",
      readOnly: draft.readOnly && holdsReadOnly(engines, engine),
      pooler: draft.pooler && (traits?.pooler ?? false),
      tns: draft.tns && engine === Engine.ORACLE,
      wallet: engine === Engine.ORACLE ? draft.wallet : "",
      aiLogin: draft.aiLogin && !traits?.file,
    },
    engines,
  );
}

/** pooled reports a draft through a connection pooler: the switch on, on an engine that takes one. */
export function pooled(draft: Draft, engines: EngineTraits[]): boolean {
  return draft.pooler && (traitsOf(engines, draft.engine)?.pooler ?? false);
}

/** targetHost is the host and port a draft names: its fields', or its URL's, a keyword/value string's among them. */
function targetHost(draft: Draft): { host: string; port: string } {
  if (draft.source === "fields") {
    return { host: draft.host.trim().toLowerCase(), port: draft.port.trim() };
  }
  const text = draft.url.trim();
  try {
    const url = new URL(text);
    return { host: url.hostname.toLowerCase(), port: url.port };
  } catch {
    const host = /(?:^|\s)host\s*=\s*'?([^\s',]+)/i.exec(text)?.[1] ?? "";
    const port = /(?:^|\s)port\s*=\s*'?(\d+)/i.exec(text)?.[1] ?? "";
    return { host: host.toLowerCase(), port };
  }
}

/**
 * knownPooler names the pooler in transaction mode a draft's host is, empty for none known: Supabase's on port
 * 6543 (its shared pooler, and the dedicated one on the database's own host; on 5432 the shared one is in session
 * mode and the host is the database), and a host whose first label ends in -pooler, as Neon names its pooled ones.
 */
export function knownPooler(draft: Draft): string {
  const { host, port } = targetHost(draft);
  if ((host.endsWith(".pooler.supabase.com") || host.endsWith(".supabase.co")) && port === "6543") {
    return "Supabase's pooler on port 6543";
  }
  if ((host.split(".")[0] ?? "").endsWith("-pooler")) {
    return "a pooled host, as Neon names one";
  }
  return "";
}

/**
 * withTarget is the draft after its host, port, or URL moves: through a pooler once it names a known one it did not
 * before, with no read-only session, which a pooler cannot hold. A switch turned off stays off while the host stays.
 */
export function withTarget(prev: Draft, next: Draft, engines: EngineTraits[]): Draft {
  if (next.pooler || knownPooler(next) === "" || knownPooler(prev) !== "") {
    return next;
  }
  return withPooler(next, true, engines);
}

/** withPooler is the draft after the switch moves: through a pooler, no read-only session. */
export function withPooler(draft: Draft, pooler: boolean, engines: EngineTraits[]): Draft {
  return pooler ? withReadOnly({ ...draft, pooler }, false, engines) : { ...draft, pooler };
}

/** withReadOnly is the draft after the switch moves: a read-only connection offers an AI client no writing. */
export function withReadOnly(draft: Draft, readOnly: boolean, engines: EngineTraits[]): Draft {
  return accessible({ ...draft, readOnly }, engines);
}

/** copyName names a duplicate: "prod copy", then "prod copy 2". */
export function copyName(name: string, taken: string[]): string {
  const base = `${name} copy`;
  for (let n = 1; ; n++) {
    const candidate = n === 1 ? base : `${base} ${n}`;
    if (!taken.includes(candidate)) {
      return candidate;
    }
  }
}

/** tunneled reports a draft that signs in to an SSH server: one named, the way to a database or to its file. */
export function tunneled(draft: Draft): boolean {
  return draft.ssh && draft.sshHost.trim() !== "";
}

/** unplaced reports a file said to be on a server, and no server named: it would be looked for on this machine. */
export function unplaced(draft: Draft, engines: EngineTraits[]): boolean {
  return (traitsOf(engines, draft.engine)?.file ?? false) && draft.ssh && !tunneled(draft);
}

/** fileKept is where a saved connection to a file goes, and with it the secret of the SSH server that holds the file. */
export function fileKept(draft: Draft): string {
  const saved = "A saved connection is written to dbSelect's config file";
  if (!tunneled(draft) || draft.sshSignIn === "agent") {
    return `${saved}.`;
  }
  const [secret, store] =
    draft.sshSignIn === "key"
      ? ["key's passphrase", draft.sshPassphraseStore]
      : ["password", draft.sshPasswordStore];
  switch (store) {
    case PasswordStore.COMMAND:
      return `${saved}, with the command that prints its SSH ${secret}.`;
    case PasswordStore.KEYRING:
      return `${saved}, and its SSH ${secret} to this machine's keyring.`;
    default:
      return `${saved}, its SSH ${secret} in plain text.`;
  }
}

/**
 * sshCommanded is what a command prints of a draft's SSH tunnel, its key's passphrase or its password, which
 * Connect once runs none of; undefined where no command prints either.
 */
export function sshCommanded(draft: Draft): "passphrase" | "password" | undefined {
  if (!tunneled(draft)) {
    return undefined;
  }
  if (draft.sshSignIn === "key" && draft.sshPassphraseStore === PasswordStore.COMMAND) {
    return "passphrase";
  }
  if (draft.sshSignIn === "password" && draft.sshPasswordStore === PasswordStore.COMMAND) {
    return "password";
  }
  return undefined;
}

/**
 * keepsPassword reports a draft that keeps a password where Store password in says: a URL, or the fields of a sign-in
 * that takes one, on an engine with a server, or a file with a password of its own.
 */
export function keepsPassword(draft: Draft, engines: EngineTraits[]): boolean {
  const traits = traitsOf(engines, draft.engine);
  return traits?.file
    ? traits.filePassword || draft.certificate.trim() !== ""
    : draft.source === "url" || takesPassword(draft);
}

/** commanded reports a draft whose password a command prints: the command store, where a password is kept. */
export function commanded(draft: Draft, engines: EngineTraits[]): boolean {
  return draft.passwordStore === PasswordStore.COMMAND && keepsPassword(draft, engines);
}
