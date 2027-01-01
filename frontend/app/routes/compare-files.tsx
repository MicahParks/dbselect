import { faArrowLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowLeft";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { Link } from "react-router";

import { FileTarget } from "~/compare/file-target";
import { Screen } from "~/components/screen";
import { fetchEngines, fetchSession } from "~/lib/session";

export async function clientLoader() {
  await Promise.all([fetchEngines(), fetchSession()]);
  return null;
}

/**
 * CompareFiles is a compare whose target is a schema snapshot. It is a screen of its own and no workspace's tab: a
 * file is no connection's, and two of them are compared with nothing open.
 */
export default function CompareFiles() {
  return (
    <Screen
      fill
      bar={
        <Link to="/" className="appbar-back" viewTransition>
          <FontAwesomeIcon icon={faArrowLeft} /> Back
        </Link>
      }
    >
      <FileTarget />
    </Screen>
  );
}
