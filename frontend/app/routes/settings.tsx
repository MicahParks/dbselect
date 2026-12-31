import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faArrowLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowLeft";
import { faBolt } from "@fortawesome/sharp-solid-svg-icons/faBolt";
import { faFileExport } from "@fortawesome/sharp-solid-svg-icons/faFileExport";
import { faFolderTree } from "@fortawesome/sharp-solid-svg-icons/faFolderTree";
import { faGaugeHigh } from "@fortawesome/sharp-solid-svg-icons/faGaugeHigh";
import { faMicrochipAi } from "@fortawesome/sharp-solid-svg-icons/faMicrochipAi";
import { faRotate } from "@fortawesome/sharp-solid-svg-icons/faRotate";
import { faShieldHalved } from "@fortawesome/sharp-solid-svg-icons/faShieldHalved";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { Link, NavLink, Outlet } from "react-router";

import { Screen } from "~/components/screen";
import { thisBuild, useLicense } from "~/lib/license";
import { fetchSettings, useSettings } from "~/lib/settings";

export async function clientLoader() {
  await fetchSettings();
  return null;
}

const pages: { to: string; label: string; icon: IconDefinition }[] = [
  { to: "/settings", label: "General", icon: faGaugeHigh },
  { to: "/settings/snippets", label: "Snippets", icon: faBolt },
  { to: "/settings/mcp", label: "AI clients", icon: faMicrochipAi },
  { to: "/settings/folder", label: "Folder", icon: faFolderTree },
  { to: "/settings/reporting", label: "Privacy", icon: faShieldHalved },
  { to: "/settings/transfer", label: "Config file", icon: faFileExport },
];

/** Settings is the settings' frame: where the file is, the pages' list beside the page, and the way back. */
export default function Settings() {
  const { data } = useSettings();
  const { data: license } = useLicense();
  return (
    <Screen
      wide
      bar={
        <Link to="/" className="appbar-back" viewTransition>
          <FontAwesomeIcon icon={faArrowLeft} /> Back
        </Link>
      }
    >
      <div className="page-head">
        <div className="page-head-text">
          <p className="eyebrow">
            {license?.version ? `dbSelect ${thisBuild(license)}` : "dbSelect"}
          </p>
          <h1>Settings</h1>
          <p className="text-quiet">
            {data?.configPath ? (
              <>
                Kept in <span className="mono">{data.configPath}</span>, dbSelect's config file on
                this machine.
              </>
            ) : (
              "This machine gives dbSelect no place for a config file. Set DBSELECT_CONFIG to one."
            )}
          </p>
        </div>
      </div>
      {data?.restartRequired && (
        <wa-callout variant="warning">
          <span slot="icon">
            <FontAwesomeIcon icon={faRotate} />
          </span>
          <strong>Restart dbSelect to apply what was saved.</strong> The sweep interval is read when
          it starts.
        </wa-callout>
      )}
      <div className="settings-layout">
        <nav className="settings-nav" aria-label="Settings">
          {pages.map((page) => (
            <NavLink key={page.to} to={page.to} end className="settings-link">
              <FontAwesomeIcon icon={page.icon} fixedWidth />
              {page.label}
            </NavLink>
          ))}
        </nav>
        <div className="settings-page panel">
          <Outlet />
        </div>
      </div>
    </Screen>
  );
}
