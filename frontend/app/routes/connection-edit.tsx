import { ConnectionForm } from "~/connect/form";
import { loadForm } from "~/connect/load";
import type { Route } from "./+types/connection-edit";

export function clientLoader({ params }: Route.ClientLoaderArgs) {
  return loadForm(params.name, false);
}

export default function ConnectionEdit({ loaderData, params }: Route.ComponentProps) {
  const { engines, draft, keyring, secretError, hasSaved, open } = loaderData;
  return (
    <ConnectionForm
      key={params.name}
      engines={engines}
      initial={draft}
      keyring={keyring}
      secretError={secretError}
      editing={params.name}
      hasSaved={hasSaved}
      open={open}
    />
  );
}
