import { useMutation } from "@tanstack/react-query";
import { useNavigate } from "react-router";

import { notify } from "~/components/toast";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import { client, errorMessage, queryClient } from "~/lib/api";
import { refreshSession } from "~/lib/session";
import { dumpQuery } from "./model";
import { reopenDump } from "./open";

/** useDumpActions are what is done with a dump, none of which touches its file. */
export function useDumpActions(connection: Connection) {
  const navigate = useNavigate();
  const failed = (err: unknown) => notify(errorMessage(err), "danger", 6000);
  const reading = useMutation({
    mutationFn: (on: boolean) =>
      client.setDumpReading({ connectionId: connection.id, reading: on }),
    onSuccess: ({ dump }) =>
      queryClient.setQueryData(dumpQuery(connection.id).queryKey, dump ?? null),
    onError: failed,
  });
  const reopen = useMutation({
    mutationFn: async () => navigate(await reopenDump(connection), { viewTransition: true }),
    onError: failed,
  });
  const close = useMutation({
    mutationFn: async () => {
      await client.disconnect({ connectionId: connection.id });
      await refreshSession();
      await navigate("/connect", { viewTransition: true });
    },
    onError: failed,
  });
  return {
    /** setReading stops the read through the file, or goes on with it. */
    setReading: (on: boolean) => reading.mutate(on),
    setting: reading.isPending,
    reopen: () => reopen.mutate(),
    reopening: reopen.isPending,
    close: () => close.mutate(),
  };
}
