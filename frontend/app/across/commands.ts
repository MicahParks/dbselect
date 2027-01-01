import { faMerge } from "@fortawesome/sharp-solid-svg-icons/faMerge";

import { type Command, useCommands } from "~/components/palette";
import { ACROSS } from "./model";
import { useOpenAcross } from "./open";

/** acrossIcon marks the query across connections wherever it is offered. */
export const acrossIcon = faMerge;

/**
 * useAcrossCommand offers the query across connections in the palette under group. offered is false where the
 * palette already lists it among the open connections.
 */
export function useAcrossCommand(group: string, offered = true): () => void {
  const { open } = useOpenAcross();
  useCommands((): Command[] =>
    offered
      ? [
          {
            id: "across",
            group,
            label: ACROSS,
            detail: "join tables of several connections",
            icon: acrossIcon,
            keywords: "join federated cross database several servers",
            run: () => open(),
          },
        ]
      : [],
  );
  return () => open();
}
