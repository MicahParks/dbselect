import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/progress-bar/progress-bar.js";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";

import { client } from "~/lib/api";

/** A filter that ends sooner than this is not told of: its rows are there before the words are read. */
const SHOWN_AFTER_MS = 600;
const ASKED_EVERY_MS = 400;

/**
 * Looking says how far a filter, a search, or a sort of a file's rows is, and gives it up. A large file is read
 * through for each, which takes a while.
 */
export function Looking({
  connectionId,
  schema,
  name,
  onCancel,
}: {
  connectionId: string;
  schema: string;
  name: string;
  onCancel: () => void;
}) {
  const [shown, setShown] = useState(false);
  useEffect(() => {
    const timer = window.setTimeout(() => setShown(true), SHOWN_AFTER_MS);
    return () => window.clearTimeout(timer);
  }, []);
  const progress = useQuery({
    queryKey: ["rowsProgress", connectionId, schema, name],
    queryFn: ({ signal }) => client.getRowsProgress({ connectionId, schema, name }, { signal }),
    enabled: shown,
    refetchInterval: ASKED_EVERY_MS,
    gcTime: 0,
    retry: false,
  });
  if (!shown) {
    return null;
  }
  const percent = Math.min(99, Math.floor((progress.data?.share ?? 0) * 100));
  return (
    <div className="looking" role="status">
      <span className="looking-words">Looking through the rows: {percent}%</span>
      <wa-progress-bar label="Rows looked through" value={percent}></wa-progress-bar>
      <wa-button size="s" appearance="outlined" onClick={onCancel}>
        Cancel
      </wa-button>
    </div>
  );
}
