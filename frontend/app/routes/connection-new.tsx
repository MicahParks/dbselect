import { ConnectionForm } from "~/connect/form";
import { loadForm } from "~/connect/load";
import type { Route } from "./+types/connection-new";

export function clientLoader({ request }: Route.ClientLoaderArgs) {
  return loadForm(new URL(request.url).searchParams.get("from"), true);
}

export default function ConnectionNew({ loaderData }: Route.ComponentProps) {
  const { engines, draft, keyring, secretError, hasSaved, open } = loaderData;
  return (
    <ConnectionForm
      key={draft.name}
      engines={engines}
      initial={draft}
      keyring={keyring}
      secretError={secretError}
      hasSaved={hasSaved}
      open={open}
    />
  );
}
