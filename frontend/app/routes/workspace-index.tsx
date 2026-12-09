import { useEffect } from "react";
import { useNavigate } from "react-router";

import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";

export default function WorkspaceIndex() {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  useEffect(() => {
    const tab = store.snapshot()[0] ?? store.newQueryTab();
    void navigate(tabHref(connection.id, tab), { replace: true });
  }, [connection.id, store, navigate]);
  return null;
}
