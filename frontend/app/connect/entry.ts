import type { MessageInitShape } from "@bufbuild/protobuf";

import {
  Engine,
  KerberosCredentials,
  PasswordStore,
  type ConnectionFieldsSchema,
  type EngineTraits,
  type SavedConnection,
  type SavedConnectionSchema,
} from "~/gen/dbselect/v1/connection_pb";
import type { ConnectRequestSchema } from "~/gen/dbselect/v1/dbselect_service_pb";
import type { DataFile } from "~/gen/dbselect/v1/files_pb";
import { joinCommand, splitCommand } from "./command";
import {
  certifies,
  commanded,
  keyed,
  loginable,
  newDraft,
  pooled,
  takesPassword,
  traitsOf,
  tunneled,
  type Draft,
} from "./draft";

/** draftOf fills the form from a saved connection as GetSavedConnection returns it, secrets included. */
export function draftOf(saved: SavedConnection, engines: EngineTraits[]): Draft {
  const draft: Draft = {
    ...newDraft(engines, false),
    name: saved.name,
    engine: saved.engine,
    passwordStore: saved.passwordStore,
    passwordCommand: joinCommand(saved.passwordCommand),
    port: String(traitsOf(engines, saved.engine)?.defaultPort ?? ""),
    readOnly: saved.readOnly,
    confirmWrites: saved.confirmWrites,
    kind: saved.kind,
    color: saved.color,
    pooler: saved.pooler,
    mcpAccess: saved.mcpAccess,
    ...(saved.mcpLogin && {
      aiLogin: true,
      aiUsername: saved.mcpLogin.username,
      aiPassword: saved.mcpLogin.password,
      aiPasswordStore: saved.mcpLogin.passwordStore,
      aiPasswordCommand: joinCommand(saved.mcpLogin.passwordCommand),
    }),
  };
  if (saved.ssh && saved.ssh.host !== "") {
    draft.ssh = true;
    draft.sshHost = saved.ssh.host;
    draft.sshPort = saved.ssh.port === 0 ? "" : String(saved.ssh.port);
    draft.sshUser = saved.ssh.user;
    draft.sshJump = saved.ssh.jump.join(", ");
    const signIn = saved.ssh.signIn;
    if (signIn.case === "keyFile") {
      const key = signIn.value;
      draft.sshSignIn = "key";
      draft.sshKeyFile = key.path;
      draft.sshPassphrase = key.passphrase;
      draft.sshPassphraseStore = key.passphraseStore;
      draft.sshPassphraseCommand = joinCommand(key.passphraseCommand);
    } else if (signIn.case === "password") {
      const password = signIn.value;
      draft.sshSignIn = "password";
      draft.sshPassword = password.password;
      draft.sshPasswordStore = password.passwordStore;
      draft.sshPasswordCommand = joinCommand(password.passwordCommand);
    }
  }
  if (saved.source.case === "url") {
    return { ...draft, source: "url", url: saved.source.value };
  }
  const target = saved.source.value?.target;
  if (target?.case === "file") {
    return { ...draft, file: target.value, password: saved.source.value?.filePassword ?? "" };
  }
  if (target?.case === "files") {
    return withFiles(draft, target.value.files);
  }
  if (target?.case === "server") {
    const server = target.value;
    const kerberos = server.kerberos;
    const oracle = server.oracle;
    const dynamo = saved.engine === Engine.DYNAMODB;
    return {
      ...draft,
      host: server.host,
      port: dynamo && server.host === "" ? "" : String(server.port),
      database: server.database,
      username: server.username,
      password: server.password,
      tlsMode: server.tlsMode,
      protocol: server.protocol,
      jwt: server.jwt,
      apiKey: server.apiKey,
      clientCertificate: server.clientCertificate?.certificate ?? "",
      clientKey: server.clientCertificate?.key ?? "",
      ...(kerberos && {
        kerberos: true,
        kerberosCredentials: kerberos.credentials,
        kerberosPrincipal: kerberos.principal,
        kerberosRealm: kerberos.realm,
        kerberosKdc: kerberos.kdc,
        kerberosKeytab: kerberos.keytab,
        kerberosConfig: kerberos.config,
        kerberosServicePrincipal: kerberos.servicePrincipal,
      }),
      ...(oracle && {
        tns: oracle.tnsAlias !== "",
        tnsAlias: oracle.tnsAlias,
        tnsAdmin: oracle.tnsAdmin,
        wallet: oracle.wallet,
      }),
      ...(dynamo && {
        awsSignIn: server.username === "" ? "profile" : "key",
        awsRegion: server.aws?.region ?? "",
        awsProfile: server.aws?.profile ?? "",
      }),
    };
  }
  return draft;
}

/** pathsOf are the paths written one a line. */
export function pathsOf(files: string): string[] {
  return files
    .split("\n")
    .map((line) => line.trim())
    .filter((path) => path !== "");
}

/** withFiles is the draft of a connection to data files, each read as it is given. */
export function withFiles(draft: Draft, files: DataFile[]): Draft {
  return {
    ...draft,
    // The other files of a striped backup are found beside the first.
    files: (files[0]?.dump ? files.slice(0, 1) : files).map((f) => f.path).join("\n"),
    layouts: Object.fromEntries(
      files.map(({ path, csv, json, workbook, dbf, added }) => [
        path,
        { csv, json, workbook, dbf, added },
      ]),
    ),
    dump: files[0]?.dump || files[0]?.backup !== undefined,
    backupSet: files[0]?.backup?.set ?? 0,
    certificate: files[0]?.backup?.certificate ?? "",
    privateKey: files[0]?.backup?.privateKey ?? "",
    password: files[0]?.backup?.password ?? "",
  };
}

/** backupOf is how a draft's backup is read, and undefined for files that are none. */
function backupOf(draft: Draft) {
  const layout = {
    set: draft.backupSet,
    certificate: draft.certificate.trim(),
    privateKey: draft.privateKey.trim(),
  };
  return layout.set > 0 || layout.certificate + layout.privateKey !== ""
    ? { ...layout, password: draft.password }
    : undefined;
}

function fieldsOf(
  draft: Draft,
  traits: EngineTraits | undefined,
): MessageInitShape<typeof ConnectionFieldsSchema> {
  if (traits?.files && draft.dump) {
    const [path = "", ...stripes] = pathsOf(draft.files);
    return {
      engine: draft.engine,
      target: {
        case: "files",
        value: { files: [{ path, backup: backupOf(draft) }, ...stripes.map((p) => ({ path: p }))] },
      },
    };
  }
  if (traits?.files) {
    const files = pathsOf(draft.files).map((path) => ({ path, ...draft.layouts[path] }));
    return { engine: draft.engine, target: { case: "files", value: { files } } };
  }
  if (traits?.file) {
    return {
      engine: draft.engine,
      target: { case: "file", value: draft.file },
      filePassword: traits.filePassword ? draft.password : undefined,
    };
  }
  if (draft.engine === Engine.DYNAMODB) {
    return { engine: draft.engine, target: { case: "server", value: awsServerOf(draft) } };
  }
  const tns = draft.tns && draft.engine === Engine.ORACLE;
  const wallet = draft.engine === Engine.ORACLE ? draft.wallet.trim() : "";
  const certificate = { certificate: draft.clientCertificate.trim(), key: draft.clientKey.trim() };
  const certified =
    certifies(draft, traits) && (certificate.certificate !== "" || certificate.key !== "");
  return {
    engine: draft.engine,
    target: {
      case: "server",
      value: {
        host: tns ? "" : draft.host,
        port: tns ? 0 : Number.parseInt(draft.port, 10) || 0,
        database: tns ? "" : draft.database,
        username:
          (draft.kerberos && !traits?.kerberosUsername) || keyed(draft, traits)
            ? ""
            : draft.username,
        password: takesPassword(draft) ? draft.password : "",
        tlsMode: draft.tlsMode,
        protocol: draft.protocol || undefined,
        jwt: (draft.jwt && !draft.kerberos && traits?.jwt) || undefined,
        apiKey: keyed(draft, traits) || undefined,
        clientCertificate: certified ? certificate : undefined,
        kerberos: draft.kerberos
          ? {
              credentials: draft.kerberosCredentials,
              principal: draft.kerberosPrincipal,
              realm: draft.kerberosRealm,
              kdc: draft.kerberosKdc,
              keytab:
                draft.kerberosCredentials === KerberosCredentials.KEYTAB
                  ? draft.kerberosKeytab
                  : "",
              config: draft.kerberosKdc === "" ? draft.kerberosConfig : "",
              servicePrincipal: draft.kerberosServicePrincipal,
            }
          : undefined,
        oracle:
          tns || wallet !== ""
            ? {
                tnsAlias: tns ? draft.tnsAlias : "",
                tnsAdmin: tns ? draft.tnsAdmin.trim() : "",
                wallet,
              }
            : undefined,
      },
    },
  };
}

/** awsServerOf is a DynamoDB draft's target: an endpoint where a host is typed, and an access key or a profile. */
function awsServerOf(draft: Draft) {
  const key = draft.awsSignIn === "key";
  const host = draft.host.trim();
  return {
    host,
    port: host === "" ? 0 : Number.parseInt(draft.port, 10) || 0,
    username: key ? draft.username.trim() : "",
    password: key ? draft.password : "",
    tlsMode: draft.tlsMode,
    aws: {
      region: draft.awsRegion.trim(),
      profile: key ? "" : draft.awsProfile.trim(),
      sessionToken: key ? draft.awsSessionToken.trim() : "",
    },
  };
}

function targetOf(draft: Draft, engines: EngineTraits[]) {
  const traits = traitsOf(engines, draft.engine);
  return {
    source:
      draft.source === "url"
        ? ({ case: "url", value: draft.url } as const)
        : ({ case: "fields", value: fieldsOf(draft, traits) } as const),
    // An http:// or https:// URL names no engine: it is the one picked above the form.
    engine: draft.source === "url" ? draft.engine : undefined,
    ssh: tunneled(draft)
      ? {
          host: draft.sshHost.trim(),
          port: Number.parseInt(draft.sshPort, 10) || 0,
          user: draft.sshUser,
          jump: splitJump(draft.sshJump),
          signIn: signInOf(draft),
        }
      : undefined,
    readOnly: draft.readOnly,
    pooler: pooled(draft, engines),
    confirmWrites: draft.confirmWrites,
    color: draft.color,
  };
}

/** splitJump is the jump hosts of one comma-separated line, each trimmed, an empty one dropped. */
export function splitJump(line: string): string[] {
  return line
    .split(",")
    .map((hop) => hop.trim())
    .filter((hop) => hop !== "");
}

/**
 * signInOf is how the tunnel signs in: a key file, or a password, each with a command's arguments and no secret
 * where a command prints it; the agent is none.
 */
function signInOf(draft: Draft) {
  if (draft.sshSignIn === "key") {
    const command = draft.sshPassphraseStore === PasswordStore.COMMAND;
    return {
      case: "keyFile",
      value: {
        path: draft.sshKeyFile.trim(),
        passphrase: command ? "" : draft.sshPassphrase,
        passphraseStore: draft.sshPassphraseStore,
        passphraseCommand: command ? splitCommand(draft.sshPassphraseCommand) : [],
      },
    } as const;
  }
  if (draft.sshSignIn === "password") {
    const command = draft.sshPasswordStore === PasswordStore.COMMAND;
    return {
      case: "password",
      value: {
        password: command ? "" : draft.sshPassword,
        passwordStore: draft.sshPasswordStore,
        passwordCommand: command ? splitCommand(draft.sshPasswordCommand) : [],
      },
    } as const;
  }
  return { case: undefined };
}

/**
 * savedOf is the entry the form saves. With a command it carries the command's arguments and no password, and a
 * database that is a file has neither, but one that has a password of its own.
 */
export function savedOf(
  draft: Draft,
  engines: EngineTraits[],
): MessageInitShape<typeof SavedConnectionSchema> {
  const command = commanded(draft, engines);
  const store =
    (draft.passwordStore === PasswordStore.COMMAND && !command) ||
    // A file without a password keeps none.
    (traitsOf(engines, draft.engine)?.filePassword && !command && draft.password === "") ||
    (draft.source === "fields" && !takesPassword(draft));
  return {
    name: draft.name.trim(),
    ...targetOf(command ? { ...draft, password: "" } : draft, engines),
    kind: draft.kind,
    mcpAccess: draft.mcpAccess,
    passwordStore: store ? PasswordStore.UNSPECIFIED : draft.passwordStore,
    passwordCommand: command ? splitCommand(draft.passwordCommand) : [],
    mcpLogin: aiLoginOf(draft, engines),
  };
}

/** aiLoginOf is the AI login the form saves: with a command, its arguments and no password. */
function aiLoginOf(draft: Draft, engines: EngineTraits[]) {
  if (!draft.aiLogin || !loginable(draft, engines)) {
    return undefined;
  }
  const command = draft.aiPasswordStore === PasswordStore.COMMAND;
  return {
    username: keyed(draft, traitsOf(engines, draft.engine)) ? "" : draft.aiUsername.trim(),
    password: command ? "" : draft.aiPassword,
    passwordStore: draft.aiPasswordStore,
    passwordCommand: command ? splitCommand(draft.aiPasswordCommand) : [],
  };
}

/** connectOf is the same connection opened once, without saving it. */
export function connectOf(
  draft: Draft,
  engines: EngineTraits[],
): MessageInitShape<typeof ConnectRequestSchema> {
  return targetOf(draft, engines);
}
