import "@awesome.me/webawesome-pro/dist/components/input/input.js";

import { FilePath } from "~/connect/fields";
import { typed } from "~/lib/events";

/** Certificate is what opens an encrypted backup: BACKUP CERTIFICATE's two files and the password it was given. */
export interface Certificate {
  certificate: string;
  privateKey: string;
  password: string;
}

/** CertificateFields are a backup's certificate and its private key, files on the machine dbSelect runs on. */
export function CertificateFields({
  value,
  password = true,
  onChange,
}: {
  value: Certificate;
  /** password is false where a command prints it. */
  password?: boolean;
  onChange: (patch: Partial<Certificate>) => void;
}) {
  return (
    <>
      <FilePath
        kind="backup-certificate"
        label="Certificate"
        placeholder="~/certs/backups.cer"
        hint="The file BACKUP CERTIFICATE wrote on the server."
        value={value.certificate}
        onChange={(certificate) => onChange({ certificate })}
      />
      <FilePath
        kind="backup-key"
        label="Private key"
        placeholder="~/certs/backups.pvk"
        hint="The file its WITH PRIVATE KEY wrote beside it."
        value={value.privateKey}
        onChange={(privateKey) => onChange({ privateKey })}
      />
      {password && (
        <wa-input
          label="Private key's password"
          type="password"
          password-toggle
          autocomplete="off"
          value={value.password}
          onInput={(e) => onChange({ password: typed(e) })}
        >
          <span slot="hint">What ENCRYPTION BY PASSWORD set when the key was written.</span>
        </wa-input>
      )}
    </>
  );
}
