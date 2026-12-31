import { useQuery } from "@tanstack/react-query";

import { openFileQuery } from "./model";

/** FileChanged marks a file that its own tab found changed on disk, or a sheet that is hidden. It asks for nothing itself. */
export function FileChanged({ connectionId, table }: { connectionId: string; table: string }) {
  const { data: file } = useQuery({ ...openFileQuery(connectionId, table), enabled: false });
  if (file && file.changed !== "") {
    return <span className="catalog-count">changed</span>;
  }
  return file?.sheetFacts?.hidden ? <span className="chip chip-quiet">hidden</span> : null;
}
