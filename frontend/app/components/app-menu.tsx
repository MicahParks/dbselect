import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import { faBars } from "@fortawesome/sharp-solid-svg-icons/faBars";
import { faBook } from "@fortawesome/sharp-solid-svg-icons/faBook";
import { faBug } from "@fortawesome/sharp-solid-svg-icons/faBug";
import { faCertificate } from "@fortawesome/sharp-solid-svg-icons/faCertificate";
import { faCircleHalfStroke } from "@fortawesome/sharp-solid-svg-icons/faCircleHalfStroke";
import { faCodeCompare } from "@fortawesome/sharp-solid-svg-icons/faCodeCompare";
import { faGear } from "@fortawesome/sharp-solid-svg-icons/faGear";
import { faKeyboard } from "@fortawesome/sharp-solid-svg-icons/faKeyboard";
import { faLightbulb } from "@fortawesome/sharp-solid-svg-icons/faLightbulb";
import { faMicrochipAi } from "@fortawesome/sharp-solid-svg-icons/faMicrochipAi";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useNavigate } from "react-router";

import { SupportType } from "~/gen/dbselect/report/v1/report_service_pb";
import { selectedValue } from "~/lib/events";
import { type Scheme, chooseScheme, useScheme } from "~/lib/scheme";
import { TOOLS_SETTINGS } from "~/lib/tools";
import { openAiWrites } from "./ai-writes";
import { openLicenseDialog } from "./license";
import { type Command, openPalette, paletteKey, useCommands } from "./palette";
import { openShortcuts } from "./shortcuts";
import { openSupport } from "./support-dialog";

const SCHEMES: { scheme: Scheme; label: string }[] = [
  { scheme: "system", label: "System" },
  { scheme: "light", label: "Light" },
  { scheme: "dark", label: "Dark" },
];

const SETTINGS = [
  { to: "/settings", label: "General", keywords: "limits page size rows timeout advanced" },
  { to: "/settings/snippets", label: "Snippets", keywords: "sql editor templates abbreviations" },
  { to: "/settings/mcp", label: "AI clients", keywords: "mcp claude cursor token server" },
  {
    to: "/settings/folder",
    label: "Folder",
    keywords: "git repository files sql share team saved queries charts dashboards",
  },
  { to: "/settings/reporting", label: "Privacy", keywords: "crash reports analytics reporting" },
  {
    to: "/settings/transfer",
    label: "Config file",
    keywords: "passwords keyring export import backup",
  },
];

/**
 * AppMenu is the menu at the end of every screen's top bar: what belongs to the app and not to what is on
 * screen. The settings, the docs, support, the color scheme, and the keyboard shortcuts.
 */
export function AppMenu() {
  const navigate = useNavigate();
  const { scheme } = useScheme();
  return (
    <wa-dropdown
      placement="bottom-end"
      onwa-select={(e) => {
        const value = selectedValue(e);
        if (value === "settings") {
          void navigate("/settings", { viewTransition: true });
        } else if (value === "ai-writes") {
          openAiWrites();
        } else if (value === "shortcuts") {
          openShortcuts();
        } else if (value === "license") {
          openLicenseDialog();
        } else if (value === "bug") {
          openSupport({ type: SupportType.BUG });
        } else if (value === "feature") {
          openSupport({ type: SupportType.FEATURE });
        } else if (value.startsWith("scheme:")) {
          chooseScheme(value.slice(7) as Scheme);
        }
      }}
    >
      <wa-button slot="trigger" appearance="plain" size="s" className="appbar-button">
        <FontAwesomeIcon icon={faBars} />
        <span className="appbar-button-label">Menu</span>
      </wa-button>
      <wa-dropdown-item value="settings">
        <FontAwesomeIcon slot="icon" icon={faGear} fixedWidth />
        Settings
      </wa-dropdown-item>
      <wa-dropdown-item href="/docs" target="_blank">
        <FontAwesomeIcon slot="icon" icon={faBook} fixedWidth />
        Docs
      </wa-dropdown-item>
      <wa-dropdown-item value="ai-writes">
        <FontAwesomeIcon slot="icon" icon={faMicrochipAi} fixedWidth />
        AI writes
      </wa-dropdown-item>
      <wa-dropdown-item value="shortcuts">
        <FontAwesomeIcon slot="icon" icon={faKeyboard} fixedWidth />
        Keyboard shortcuts
      </wa-dropdown-item>
      <wa-dropdown-item value="license">
        <FontAwesomeIcon slot="icon" icon={faCertificate} fixedWidth />
        License
      </wa-dropdown-item>
      <wa-dropdown-item value="">
        <FontAwesomeIcon slot="icon" icon={faCircleHalfStroke} fixedWidth />
        Appearance
        {SCHEMES.map((s) => (
          <wa-dropdown-item
            key={s.scheme}
            slot="submenu"
            type="checkbox"
            checked={s.scheme === scheme}
            value={`scheme:${s.scheme}`}
          >
            {s.label}
          </wa-dropdown-item>
        ))}
      </wa-dropdown-item>
      <wa-divider></wa-divider>
      <wa-dropdown-item value="bug">
        <FontAwesomeIcon slot="icon" icon={faBug} fixedWidth />
        Report a bug
      </wa-dropdown-item>
      <wa-dropdown-item value="feature">
        <FontAwesomeIcon slot="icon" icon={faLightbulb} fixedWidth />
        Request a feature
      </wa-dropdown-item>
    </wa-dropdown>
  );
}

/** SchemeButton flips between light and dark where the app's menu is not drawn: the docs' own window. */
export function SchemeButton() {
  const { dark } = useScheme();
  return (
    <>
      <wa-button
        id="scheme-button"
        className="appbar-button"
        appearance="plain"
        size="s"
        onClick={() => chooseScheme(dark ? "light" : "dark")}
      >
        <FontAwesomeIcon icon={faCircleHalfStroke} />
        <span className="appbar-button-label">Appearance</span>
      </wa-button>
      <wa-tooltip for="scheme-button">Switch to {dark ? "light" : "dark"}</wa-tooltip>
    </>
  );
}

/** PaletteButton opens the command palette: a search field to the eye, with its shortcut, and a button to the hand. */
export function PaletteButton() {
  return (
    <button type="button" className="palette-button" onClick={openPalette}>
      <FontAwesomeIcon icon={faMagnifyingGlass} />
      <span className="palette-button-label">Search</span>
      <kbd className="palette-button-key">{paletteKey()}</kbd>
    </button>
  );
}

/** useAppCommands offers the command palette what every screen has: the app's own places and choices. */
export function useAppCommands() {
  const navigate = useNavigate();
  useCommands((): Command[] => [
    {
      id: "app:connections",
      group: "dbSelect",
      label: "Connections",
      detail: "every saved connection",
      icon: faPlug,
      keywords: "connect home saved",
      run: () => void navigate("/connect", { viewTransition: true }),
    },
    {
      id: "app:new-connection",
      group: "dbSelect",
      label: "New connection…",
      icon: faPlug,
      keywords: "add database",
      run: () => void navigate("/connect/new", { viewTransition: true }),
    },
    {
      id: "app:compare-snapshots",
      group: "dbSelect",
      label: "Compare two schema snapshots…",
      detail: "writes a migration",
      icon: faCodeCompare,
      keywords: "files diff up down sql",
      run: () => void navigate("/compare", { viewTransition: true }),
    },
    ...SETTINGS.map((page) => ({
      id: `app:settings:${page.to}`,
      group: "dbSelect",
      label: `Settings: ${page.label}`,
      icon: faGear,
      keywords: page.keywords,
      run: () => void navigate(page.to, { viewTransition: true }),
    })),
    {
      id: "app:settings:tools",
      group: "dbSelect",
      label: "Settings: Database tools",
      detail: "General",
      icon: faGear,
      keywords: "pg_dump pg_restore mysqldump sqlite3 path dump restore",
      run: () => void navigate(TOOLS_SETTINGS, { viewTransition: true }),
    },
    {
      id: "app:docs",
      group: "dbSelect",
      label: "Docs",
      icon: faBook,
      keywords: "help manual documentation",
      run: () => void window.open("/docs", "_blank"),
    },
    {
      id: "app:shortcuts",
      group: "dbSelect",
      label: "Keyboard shortcuts",
      icon: faKeyboard,
      keywords: "keys hotkeys",
      run: openShortcuts,
    },
    ...SCHEMES.map((s) => ({
      id: `app:scheme:${s.scheme}`,
      group: "dbSelect",
      label: `Appearance: ${s.label}`,
      icon: faCircleHalfStroke,
      keywords: "theme color scheme dark light mode",
      run: () => chooseScheme(s.scheme),
    })),
    {
      id: "app:bug",
      group: "dbSelect",
      label: "Report a bug",
      icon: faBug,
      keywords: "support help",
      run: () => openSupport({ type: SupportType.BUG }),
    },
    {
      id: "app:feature",
      group: "dbSelect",
      label: "Request a feature",
      icon: faLightbulb,
      keywords: "support idea",
      run: () => openSupport({ type: SupportType.FEATURE }),
    },
  ]);
}
