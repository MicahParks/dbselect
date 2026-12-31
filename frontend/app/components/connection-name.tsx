import { markOf } from "~/lib/mark";
import { useSavedConnections } from "~/lib/session";

/** ConnectionName is a saved connection's name on its color, where no workspace is open to say it. */
export function ConnectionName({ name }: { name: string }) {
  const color = useSavedConnections().data?.connections.find((c) => c.name === name)?.color ?? "";
  return (
    <span className="chip chip-name mark-chip" {...markOf(color)}>
      {name}
    </span>
  );
}
