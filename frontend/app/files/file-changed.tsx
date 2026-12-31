import { useQuery } from "@tanstack/react-query";

import { openFileQuery } from "./model";

/** FileChanged marks a file that its own tab found changed on disk. It asks for nothing itself. */
export function FileChanged({ connectionId, table }: { connectionId: string; table: string }) {
  const { data: file } = useQuery({ ...openFileQuery(connectionId, table), enabled: false });
  return file && file.changed !== "" ? <span className="catalog-count">changed</span> : null;
}
