import { useRevalidator } from "react-router";

import { fetchSavedConnections } from "~/lib/session";
import { ExportConfig } from "~/settings/export";
import { ImportConfig } from "~/settings/import";
import { Passwords } from "~/settings/passwords";
import { SettingsHead } from "~/settings/row";
import type { Route } from "./+types/settings-transfer";

export async function clientLoader() {
  const { connections } = await fetchSavedConnections();
  return { saved: connections };
}

/** SettingsTransfer is the Config file page: where its passwords are kept, and its parts out to a file and in from one. */
export default function SettingsTransfer({ loaderData }: Route.ComponentProps) {
  const revalidator = useRevalidator();
  const { saved } = loaderData;
  return (
    <div className="settings-body">
      <SettingsHead title="Config file">
        The one file dbSelect keeps: its saved connections, their charts and queries, the license,
        and every setting. Move its passwords to the keyring, take parts of it to another dbSelect,
        or bring another's in.
      </SettingsHead>
      <Passwords />
      <ExportConfig key={saved.map((c) => c.name).join("\n")} saved={saved} />
      <ImportConfig onImported={() => void revalidator.revalidate()} />
    </div>
  );
}
