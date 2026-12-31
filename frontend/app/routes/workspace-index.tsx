import { useEffect } from "react";
import { useNavigate } from "react-router";

import { isDump } from "~/files/model";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";

export default function WorkspaceIndex() {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  useEffect(() => {
    const tab = isDump(connection)
      ? store.openDump()
      : (store.snapshot()[0] ?? store.newQueryTab());
    void navigate(tabHref(connection.id, tab), { replace: true });
  }, [connection, store, navigate]);
  return null;
}
