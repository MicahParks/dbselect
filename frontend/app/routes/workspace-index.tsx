import { useEffect } from "react";
import { useNavigate } from "react-router";

import { isAcross } from "~/across/model";
import { carried } from "~/across/open";
import { isDump } from "~/files/model";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";

export default function WorkspaceIndex() {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  useEffect(() => {
    // A statement sent to the query across connections opens there in a tab of its own.
    const sent = isAcross(connection) ? carried() : null;
    const tab = isDump(connection)
      ? store.openDump()
      : sent !== null
        ? store.newQueryTab(sent)
        : (store.snapshot()[0] ?? store.newQueryTab());
    void navigate(tabHref(connection.id, tab), { replace: true });
  }, [connection, store, navigate]);
  return null;
}
