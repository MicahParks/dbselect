import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useState } from "react";
import { NavLink } from "react-router";

import type { Badge } from "~/lib/folder";
import { persist, persisted } from "~/lib/persist";

/** SideItem is one saved query, dashboard, or chart in the sidebar. */
export interface SideItem {
  id: string;
  title: string;
  href: string;
  icon: IconDefinition;
  /** badge marks the item beside its title: "unsaved", or "all" for a query of every connection. */
  badge?: Badge;
  /** hint is the whole of what the row has no room for: a file's path. */
  hint?: string;
  open: () => void;
  /** menu is drawn after the item, at the row's end. */
  menu?: ReactNode;
}

/** SideGroup is items under a row that opens and shuts them: a subfolder, or what is kept elsewhere. */
export interface SideGroup {
  /** key tells the group apart, and is what its being open or shut is kept under. */
  key: string;
  label: string;
  icon?: IconDefinition;
  /** shut is a group that starts so. */
  shut?: boolean;
  items: SideItem[];
}

/**
 * SideList is a sidebar list of what this connection keeps beside its schemas: its saved queries, its dashboards,
 * or its charts.
 * It draws nothing while there is none.
 */
export function SideList({
  label,
  items,
  groups = [],
  status,
}: {
  label: string;
  items: SideItem[];
  groups?: SideGroup[];
  /** status stands at the title's far side. */
  status?: ReactNode;
}) {
  const drawn = groups.filter((g) => g.items.length > 0);
  if (items.length === 0 && drawn.length === 0) {
    return null;
  }
  return (
    <nav className="side-list" aria-label={label}>
      <div className="side-list-head">
        <h2 className="eyebrow side-list-title">{label}</h2>
        {status}
      </div>
      <ul>
        {items.map((item) => (
          <SideRow key={item.id} item={item} />
        ))}
        {drawn.map((group) => (
          <Group key={group.key} group={group} />
        ))}
      </ul>
    </nav>
  );
}

function SideRow({ item }: { item: SideItem }) {
  return (
    <li className="side-row">
      <NavLink to={item.href} className="side-link" title={item.hint} onClick={item.open}>
        <FontAwesomeIcon icon={item.icon} className="catalog-icon" fixedWidth />
        <span className="truncate">{item.title}</span>
        {item.badge && (
          <span
            className={["chip side-badge", item.badge.tone && `chip-${item.badge.tone}`]
              .filter(Boolean)
              .join(" ")}
          >
            {item.badge.text}
          </span>
        )}
      </NavLink>
      {item.menu}
    </li>
  );
}

function Group({ group }: { group: SideGroup }) {
  const key = `dbselect.side:${group.key}`;
  const [open, setOpen] = useState(
    () => (persisted(key) ?? (group.shut ? "shut" : "open")) === "open",
  );
  const turn = (next: boolean) => {
    setOpen(next);
    persist(key, next ? "open" : "shut");
  };
  return (
    <li className="side-group">
      <button
        type="button"
        className="side-group-row"
        aria-expanded={open}
        onClick={() => turn(!open)}
        onKeyDown={(event) => {
          if (event.key === "ArrowRight" || event.key === "ArrowLeft") {
            event.preventDefault();
            turn(event.key === "ArrowRight");
          }
        }}
      >
        <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} fixedWidth />
        {group.icon && <FontAwesomeIcon icon={group.icon} className="catalog-icon" fixedWidth />}
        <span className="truncate">{group.label}</span>
        <span className="catalog-count">{group.items.length}</span>
      </button>
      {open && (
        <ul>
          {group.items.map((item) => (
            <SideRow key={item.id} item={item} />
          ))}
        </ul>
      )}
    </li>
  );
}
