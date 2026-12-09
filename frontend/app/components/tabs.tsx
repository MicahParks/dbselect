import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { KeyboardEvent, ReactNode } from "react";

/** TabChoice is one tab of a Tabs. */
export interface TabChoice<T extends string> {
  name: T;
  label: string;
  icon?: IconDefinition;
  /** count is drawn after the label: how many things the tab holds. */
  count?: number;
  disabled?: boolean;
}

/**
 * Tabs is a row of tabs that picks one panel of a screen: the app's own, since a tab row sits inside a bar
 * beside other things, where a tab group's shadow root would not let it. `base` begins each tab's and each
 * panel's id, which name each other.
 */
export function Tabs<T extends string>({
  label,
  base,
  tabs,
  active,
  onChange,
  className,
}: {
  label: string;
  base: string;
  tabs: TabChoice<T>[];
  active: T;
  onChange: (name: T) => void;
  className?: string;
}) {
  const move = (event: KeyboardEvent<HTMLDivElement>) => {
    const open = tabs.filter((t) => !t.disabled);
    const at = open.findIndex((t) => t.name === active);
    const to =
      event.key === "ArrowRight"
        ? open[(at + 1) % open.length]
        : event.key === "ArrowLeft"
          ? open[(at - 1 + open.length) % open.length]
          : event.key === "Home"
            ? open[0]
            : event.key === "End"
              ? open[open.length - 1]
              : undefined;
    if (!to) {
      return;
    }
    event.preventDefault();
    onChange(to.name);
    document.getElementById(tabId(base, to.name))?.focus();
  };
  return (
    <div role="tablist" aria-label={label} className={`tabs ${className ?? ""}`} onKeyDown={move}>
      {tabs.map((tab) => (
        <button
          key={tab.name}
          type="button"
          role="tab"
          id={tabId(base, tab.name)}
          className="tabs-tab"
          aria-selected={tab.name === active}
          aria-controls={panelId(base, tab.name)}
          tabIndex={tab.name === active ? 0 : -1}
          disabled={tab.disabled}
          onClick={() => onChange(tab.name)}
        >
          {tab.icon && <FontAwesomeIcon icon={tab.icon} />}
          {tab.label}
          {tab.count !== undefined && <span className="tabs-count">{tab.count}</span>}
        </button>
      ))}
    </div>
  );
}

/** TabPanel is what one tab of a Tabs shows. It stays drawn while another is shown, so it keeps what it holds. */
export function TabPanel({
  base,
  name,
  active,
  className,
  children,
}: {
  base: string;
  name: string;
  active: boolean;
  className?: string;
  children: ReactNode;
}) {
  return (
    <div
      role="tabpanel"
      id={panelId(base, name)}
      aria-labelledby={tabId(base, name)}
      className={className}
      hidden={!active}
    >
      {children}
    </div>
  );
}

const tabId = (base: string, name: string) => `${base}-tab-${name}`;
const panelId = (base: string, name: string) => `${base}-panel-${name}`;
