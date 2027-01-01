import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faCircleInfo } from "@fortawesome/sharp-solid-svg-icons/faCircleInfo";
import { faFolderOpen } from "@fortawesome/sharp-solid-svg-icons/faFolderOpen";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { CSSProperties } from "react";

import { Engine, type EngineTraits } from "~/gen/dbselect/v1/connection_pb";
import { desktop, type FileKind } from "~/lib/desktop";
import { engineText } from "~/lib/engine";
import { typed } from "~/lib/events";
import { AwsFields } from "./aws-fields";
import { CertificateFields } from "~/backup/certificate-fields";
import { certifies, cloudTarget, keyed, kerberosOver, takesPassword, withPort } from "./draft";
import type { FieldsProps } from "./field-group";
import { KerberosFields } from "./kerberos-fields";
import { SshServer } from "./ssh-fields";
import { TnsFields } from "./tns-fields";

/** DOCS_COMMAND is the docs' section on writing a password command, with each password manager's. */
const DOCS_COMMAND = "/docs/passwords#a-password-from-a-command";

/** CommandDocs links to the docs' section on password commands, in a tab or a window of its own. */
export function CommandDocs({ children }: { children: string }) {
  return (
    <a href={DOCS_COMMAND} target="_blank" rel="noreferrer">
      {children}
    </a>
  );
}

/** ServerFields are a server's fields. With password off, a command prints the password and none is typed. */
export function ServerFields({
  draft,
  set,
  traits,
  password,
}: FieldsProps & { traits?: EngineTraits; password: boolean }) {
  if (draft.engine === Engine.DYNAMODB) {
    return <AwsFields draft={draft} set={set} traits={traits} password={password} />;
  }
  const words = engineText(draft.engine);
  const protocols = traits?.protocols ?? [];
  const oracle = draft.engine === Engine.ORACLE;
  const certified = certifies(draft, traits) && draft.clientCertificate.trim() !== "";
  const kerberos = kerberosOver(traits, draft.protocol);
  return (
    <div className="field-grid">
      {protocols.length > 1 && (
        <wa-select
          label="Protocol"
          value={draft.protocol || protocols[0]?.name}
          style={{ gridColumn: "span 3" }}
          onInput={(e) =>
            set(withPort(draft, { protocol: String((e.target as WaSelect).value) }, traits))
          }
        >
          {protocols.map((p) => (
            <wa-option key={p.name} value={p.name}>
              {p.label}
            </wa-option>
          ))}
        </wa-select>
      )}
      {oracle && (
        <wa-select
          label="Connect by"
          value={draft.tns ? "tns" : "host"}
          style={{ gridColumn: "span 3" }}
          onInput={(e) => set({ tns: (e.target as WaSelect).value === "tns" })}
        >
          <wa-option value="host">A host and a service</wa-option>
          <wa-option value="tns">A TNS alias</wa-option>
        </wa-select>
      )}
      {oracle && draft.tns ? (
        <TnsFields draft={draft} set={set} />
      ) : (
        <>
          <wa-input
            label="Host"
            value={draft.host}
            style={{ gridColumn: "span 2" }}
            onInput={(e) => {
              const host = typed(e);
              const cloud = draft.engine === Engine.ELASTICSEARCH ? cloudTarget(host) : null;
              set(cloud ? { ...cloud, tlsMode: "verify" } : { host });
            }}
          >
            {draft.engine === Engine.ELASTICSEARCH && (
              <span slot="hint">
                Or Elastic Cloud's Cloud ID, which fills the host, the port, and TLS.
              </span>
            )}
          </wa-input>
          <wa-input
            label="Port"
            type="number"
            min={1}
            max={65535}
            value={draft.port}
            onInput={(e) => set({ port: typed(e) })}
          ></wa-input>
          {words.database && (
            <wa-input
              label={words.database}
              placeholder={words.databasePlaceholder}
              value={draft.database}
              style={{ gridColumn: "span 3" }}
              onInput={(e) => set({ database: typed(e) })}
            >
              {words.databaseHint && <span slot="hint">{words.databaseHint}</span>}
            </wa-input>
          )}
        </>
      )}
      {oracle && (
        <wa-input
          label="Wallet directory"
          placeholder="~/wallets/prod"
          value={draft.wallet}
          className="mono-value"
          style={{ gridColumn: "span 3" }}
          onInput={(e) => set({ wallet: typed(e) })}
        >
          <span slot="hint">
            An auto-login wallet: the directory holding its cwallet.sso, as an Autonomous Database's
            wallet unzips. Over TCPS dbSelect presents its certificate and trusts the ones it holds.
            It needs the TLS mode verify or require.
          </span>
        </wa-input>
      )}
      {(kerberos || traits?.jwt || traits?.apiKey) && (
        <wa-select
          label="Sign in with"
          value={
            draft.kerberos
              ? "kerberos"
              : draft.jwt
                ? "jwt"
                : keyed(draft, traits)
                  ? "apiKey"
                  : "password"
          }
          style={{ gridColumn: "span 3" }}
          onInput={(e) => {
            const by = (e.target as WaSelect).value;
            set({ kerberos: by === "kerberos", jwt: by === "jwt", apiKey: by === "apiKey" });
          }}
        >
          <wa-option value="password">A user and a password</wa-option>
          {traits?.jwt && <wa-option value="jwt">A JWT</wa-option>}
          {traits?.apiKey && <wa-option value="apiKey">An API key</wa-option>}
          {kerberos && <wa-option value="kerberos">Kerberos</wa-option>}
        </wa-select>
      )}
      {draft.kerberos && <KerberosFields draft={draft} set={set} traits={traits} />}
      {!keyed(draft, traits) && (!draft.kerberos || traits?.kerberosUsername) && (
        <UsernameField
          draft={draft}
          set={set}
          certified={certified}
          anonymous={traits?.apiKey ?? false}
        />
      )}
      {password && takesPassword(draft) && (
        <wa-input
          label={
            draft.jwt
              ? "JWT"
              : keyed(draft, traits)
                ? "API key"
                : draft.kerberos
                  ? "Kerberos password"
                  : "Password"
          }
          type="password"
          password-toggle
          autocomplete={
            draft.jwt || draft.kerberos || keyed(draft, traits) ? "off" : "current-password"
          }
          value={draft.password}
          style={{ gridColumn: "span 3" }}
          onInput={(e) => set({ password: typed(e) })}
        >
          {keyed(draft, traits) && (
            <span slot="hint">
              Its encoded form, or its id and its key joined by a colon, as Kibana shows them.
            </span>
          )}
          {draft.jwt && (
            <span slot="hint">
              Sent as a bearer token over TLS. A token that expires is best printed by a{" "}
              <CommandDocs>command</CommandDocs> at each connect.
            </span>
          )}
        </wa-input>
      )}
      {/* Keyed by the engine: the select keeps the label of its empty option as it first showed it. */}
      <wa-select
        key={draft.engine}
        label={words.tlsLabel}
        value={draft.tlsMode}
        style={{ gridColumn: "span 3" }}
        onInput={(e) =>
          set(withPort(draft, { tlsMode: String((e.target as WaSelect).value) }, traits))
        }
      >
        <wa-option value="">default ({words.tlsDefault})</wa-option>
        {(traits?.tlsModes ?? []).map((mode) => (
          <wa-option key={mode} value={mode}>
            {mode}
          </wa-option>
        ))}
        {oracle && draft.tns && (
          <span slot="hint">
            Picking an alias sets it: a TCPS alias takes verify, or require to skip checking the
            server's certificate.
          </span>
        )}
      </wa-select>
      {certifies(draft, traits) && <ClientCertificateFields draft={draft} set={set} />}
    </div>
  );
}

/**
 * UsernameField is the server's user: the principal's name by default under Kerberos, and optional where a JWT or a
 * client certificate with no password names one the server maps.
 */
function UsernameField({
  draft,
  set,
  certified,
  anonymous,
}: FieldsProps & { certified: boolean; anonymous: boolean }) {
  const mapped = draft.jwt || (certified && !draft.kerberos);
  const words = engineText(draft.engine);
  return (
    <wa-input
      label="Username"
      autocomplete={draft.kerberos || draft.jwt ? "off" : "username"}
      placeholder={
        draft.kerberos
          ? draft.kerberosPrincipal.split("@")[0] || "the principal's"
          : draft.jwt
            ? "the token's subject"
            : words.usernamePlaceholder
      }
      value={draft.username}
      style={{ gridColumn: "span 3" }}
      onInput={(e) => set({ username: typed(e) })}
    >
      {draft.engine === Engine.MONGODB && (
        <span slot="hint">
          Empty connects without signing in, to a server that has no access control.
        </span>
      )}
      {anonymous && (
        <span slot="hint">
          Empty, with no password, signs in as no one, as a cluster without security takes.
        </span>
      )}
      {draft.kerberos && (
        <span slot="hint">
          Empty signs in as the principal's name without its realm. Name another user where the
          server maps the principal to it.
        </span>
      )}
      {mapped && (
        <span slot="hint">
          {draft.jwt
            ? "Empty signs in as the user the server maps the token to."
            : "With no password, empty signs in as the user the server maps the certificate to."}{" "}
          A user named is the session's, which the server must let that user act as.
        </span>
      )}
      {!draft.kerberos && !mapped && words.usernameHint && (
        <span slot="hint">{words.usernameHint}</span>
      )}
    </wa-input>
  );
}

/** ClientCertificateFields are a certificate presented under TLS and its key: PEM files on this machine. */
function ClientCertificateFields({ draft, set }: FieldsProps) {
  const files = [
    {
      field: "clientCertificate",
      kind: "certificate",
      label: "Client certificate",
      placeholder: "~/certs/me.pem",
      hint: "Optional. A PEM file: the certificate, then any intermediates.",
    },
    {
      field: "clientKey",
      kind: "key",
      label: "Client key",
      placeholder: "~/certs/me.key",
      hint: "Its private key, a PEM file unencrypted.",
    },
  ] as const;
  return files.map((f) => (
    <FilePath
      key={f.field}
      kind={f.kind}
      label={f.label}
      placeholder={f.placeholder}
      hint={f.hint}
      value={draft[f.field]}
      style={{ gridColumn: "span 3" }}
      onChange={(path) => set({ [f.field]: path })}
    />
  ));
}

/** FilePath is a file's path on this machine: typed, or in the desktop app picked in the OS's own dialog. */
export function FilePath({
  kind,
  label,
  placeholder,
  hint,
  value,
  style,
  onChange,
}: {
  kind: FileKind;
  label: string;
  placeholder: string;
  hint?: string;
  value: string;
  style?: CSSProperties;
  onChange: (path: string) => void;
}) {
  const browse = async () => {
    const chosen = await desktop()?.pickFile(kind);
    if (chosen) {
      onChange(chosen);
    }
  };
  return (
    <div className="file-field" style={style}>
      <wa-input
        label={label}
        placeholder={placeholder}
        value={value}
        className="mono-value"
        onInput={(e) => onChange(typed(e))}
      >
        {hint && <span slot="hint">{hint}</span>}
      </wa-input>
      {desktop()?.pickFile && (
        <wa-button appearance="outlined" onClick={() => void browse()}>
          <FontAwesomeIcon icon={faFolderOpen} /> Browse…
        </wa-button>
      )}
    </div>
  );
}

/**
 * FilePlace is where a database that is a file is: on the machine dbSelect runs on, or on a server, with the SSH
 * server that holds it.
 */
export function FilePlace({ draft, set, keyring }: FieldsProps & { keyring: boolean }) {
  return (
    <>
      <wa-select
        label="The file is"
        value={draft.ssh ? "server" : "here"}
        onInput={(e) => set({ ssh: (e.target as WaSelect).value === "server" })}
      >
        <wa-option value="here">On this machine</wa-option>
        <wa-option value="server">On a server, over SSH</wa-option>
      </wa-select>
      {draft.ssh && (
        <div className="wa-stack wa-gap-m" role="group" aria-labelledby="ssh-server">
          <div className="wa-stack wa-gap-2xs">
            <h3 id="ssh-server" className="wa-heading-m" style={{ margin: 0 }}>
              SSH server
            </h3>
            <p className="text-quiet" style={{ margin: 0, fontSize: "var(--wa-font-size-s)" }}>
              The server that holds the file. dbSelect signs in as it does for a tunnel, and checks
              its host key the same way.
            </p>
          </div>
          <SshServer draft={draft} set={set} keyring={keyring} />
        </div>
      )}
    </>
  );
}

/** FileField is a database that is a file: its path, on the machine dbSelect runs on or on the SSH server. */
export function FileField({ draft, set }: FieldsProps) {
  if (draft.ssh) {
    return (
      <wa-input
        label="File on the server"
        placeholder="/var/lib/app/app.db"
        value={draft.file}
        className="mono-value"
        autocomplete="off"
        spellcheck={false}
        onInput={(e) => set({ file: typed(e) })}
      >
        <span slot="hint">
          A path on {draft.sshHost.trim() || "the server"}: absolute, or from the SSH user's home
          (~/app.db).
        </span>
      </wa-input>
    );
  }
  return (
    <div className="wa-stack wa-gap-xs">
      <FilePath
        kind="database"
        label="Database file"
        placeholder="~/data/app.db"
        value={draft.file}
        onChange={(file) => set({ file })}
      />
      <span className="text-quiet" style={{ fontSize: "var(--wa-font-size-s)" }}>
        A path on this machine, to a file that exists.
      </span>
    </div>
  );
}

/** DumpField is a connection to one database dump, its file or its folder, or to a backup, on dbSelect's machine. */
export function DumpField({ draft, set, password }: FieldsProps & { password: boolean }) {
  const browseFolder = async () => {
    const folder = await desktop()?.pickFolder();
    if (folder) {
      set({ files: folder });
    }
  };
  // The certificate's fields are a backup's, which its name tells, and stay with a draft that has them.
  const backup = /\.bak\s*$/i.test(draft.files) || draft.certificate + draft.privateKey !== "";
  return (
    <div className="wa-stack wa-gap-xs">
      {draft.files.trim().includes("\n") ? (
        <wa-textarea
          className="mono-value"
          label="Dump or backup"
          rows={3}
          resize="auto"
          spellcheck={false}
          value={draft.files}
          onInput={(e) => set({ files: typed(e) })}
        >
          <span slot="hint">The files of a striped backup, one path a line.</span>
        </wa-textarea>
      ) : (
        <FilePath
          kind="dump-to-open"
          label="Dump or backup"
          placeholder="~/backups/shop.sql.gz"
          value={draft.files}
          onChange={(files) => set({ files })}
        />
      )}
      <span className="text-quiet" style={{ fontSize: "var(--wa-font-size-s)" }}>
        A path on this machine, to what pg_dump, mysqldump, or mariadb-dump wrote: a .sql file,
        compressed or not, an archive (-Fc), or the folder of a directory dump (-Fd). Or to a SQL
        Server backup, a .bak file. It is read only, and no database is needed.
      </span>
      {desktop()?.pickFolder && (
        <div>
          <wa-button size="s" appearance="plain" onClick={() => void browseFolder()}>
            <FontAwesomeIcon icon={faFolderOpen} /> Pick a dump folder…
          </wa-button>
        </div>
      )}
      {backup && (
        <>
          <p className="stage-note">An encrypted SQL Server backup opens with its certificate.</p>
          <CertificateFields value={draft} password={password} onChange={set} />
        </>
      )}
    </div>
  );
}

/** FilesField is a connection to data files: their paths, one a line, on the machine dbSelect runs on. */
export function FilesField({ draft, set }: FieldsProps) {
  const browse = async () => {
    const chosen = (await desktop()?.pickDataFiles()) ?? [];
    if (chosen.length > 0) {
      const before = draft.files.split("\n").filter((path) => path.trim() !== "");
      set({ files: [...new Set([...before, ...chosen])].join("\n") });
    }
  };
  return (
    <div className="file-field">
      <wa-textarea
        className="mono-value"
        label="Files"
        placeholder={"~/data/orders.csv\n~/data/customers.xlsx"}
        rows={3}
        resize="auto"
        spellcheck={false}
        value={draft.files}
        onInput={(e) => set({ files: typed(e) })}
      >
        <span slot="hint">
          One path a line, on this machine. Each file is a table, and each sheet of a workbook,
          opened read-only: dbSelect never writes to it. A database dump or backup is a choice of
          its own above.
        </span>
      </wa-textarea>
      {desktop()?.pickDataFiles && (
        <wa-button appearance="outlined" onClick={() => void browse()}>
          <FontAwesomeIcon icon={faFolderOpen} /> Browse…
        </wa-button>
      )}
    </div>
  );
}

/** BesideApp says what a file on a server and the app that writes to it are to each other. */
export function BesideApp() {
  return (
    <wa-callout variant="neutral">
      <span slot="icon">
        <FontAwesomeIcon icon={faCircleInfo} />
      </span>
      <strong>If an app is writing to this file</strong>
      <div className="wa-stack wa-gap-xs">
        <p style={{ margin: 0 }}>
          dbSelect runs the server's own sqlite3 beside your app, so the file's locks and its
          write-ahead log are kept. Nothing is copied here and nothing is written back over the
          app's rows.
        </p>
        <p style={{ margin: 0 }}>
          The two take turns. While a change of yours is uncommitted, the app cannot write and may
          fail with “database is locked”; while the app writes, yours waits.
        </p>
        <p style={{ margin: 0 }}>
          To be sure nothing is written from here, turn on Read-only under More options.
        </p>
      </div>
    </wa-callout>
  );
}

/** UrlField is a connection URL. With password off, a command prints the whole URL and this one holds no password. */
export function UrlField({ draft, set, password }: FieldsProps & { password: boolean }) {
  const words = engineText(draft.engine);
  return (
    <wa-input
      label="Connection URL"
      placeholder={password ? words.urlExample : words.urlExample.replace(":password@", "@")}
      value={draft.url}
      className="mono-value"
      onInput={(e) => set({ url: typed(e) })}
    >
      <span slot="hint">
        {words.urlHint} A scheme that names another database connects to that one instead.
      </span>
    </wa-input>
  );
}

/** CommandField is the command that prints the password, as one line. */
export function CommandField({ draft, set }: FieldsProps) {
  return (
    <wa-input
      label="Command"
      placeholder="op read op://Prod/db/password"
      value={draft.passwordCommand}
      className="mono-value"
      autocomplete="off"
      spellcheck={false}
      onInput={(e) => set({ passwordCommand: typed(e) })}
    >
      <span slot="hint">
        One line, run as it is: no shell reads it, so <code>$VAR</code>, <code>~</code>, and{" "}
        <code>|</code> do nothing, and a part that holds a space goes in quotes.{" "}
        {draft.source === "url"
          ? "It prints the whole connection URL, password included, on its first line: enter the URL above without its password."
          : "It prints the password on its first line."}{" "}
        <CommandDocs>The command for 1Password, Bitwarden, and pass</CommandDocs>
      </span>
    </wa-input>
  );
}
