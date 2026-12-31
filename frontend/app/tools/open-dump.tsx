import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faFileZipper } from "@fortawesome/sharp-solid-svg-icons/faFileZipper";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { openPaths } from "~/files/open";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { closeToolDialog } from "./open";

/** opensDump reports a dump of an engine, in a format of its own tool, that can be opened without a server. */
export function opensDump(engine: Engine, format: string): boolean {
  return (
    [Engine.POSTGRESQL, Engine.MYSQL, Engine.MARIADB].includes(engine) &&
    !["directory", "tar"].includes(format)
  );
}

/** OpenDump leaves a tool's dialog to open its dump as a read-only connection. */
export function OpenDump({ path, label, why }: { path: string; label: string; why: string }) {
  return (
    <span className="open-dump">
      <wa-button
        size="s"
        appearance="plain"
        onClick={() => {
          closeToolDialog();
          openPaths([path]);
        }}
      >
        <span slot="start">
          <FontAwesomeIcon icon={faFileZipper} />
        </span>
        {label}
      </wa-button>
      <span className="text-quiet">{why}</span>
    </span>
  );
}
