import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";
import { NavLink } from "react-router";

/** SideItem is one saved query, dashboard, or chart in the sidebar. */
interface SideItem {
  id: string;
  title: string;
  href: string;
  icon: IconDefinition;
  /** badge marks the item beside its title: "unsaved", or "all" for a query of every connection. */
  badge?: string;
  open: () => void;
  /** menu is drawn after the item, at the row's end. */
  menu?: ReactNode;
}

/**
 * SideList is a sidebar list of what this connection keeps beside its schemas: its saved queries, its dashboards,
 * or its charts.
 * It draws nothing while there is none.
 */
export function SideList({ label, items }: { label: string; items: SideItem[] }) {
  if (items.length === 0) {
    return null;
  }
  return (
    <nav className="side-list" aria-label={label}>
      <h2 className="eyebrow side-list-title">{label}</h2>
      <ul>
        {items.map((item) => (
          <li key={item.id} className="side-row">
            <NavLink to={item.href} className="side-link" onClick={item.open}>
              <FontAwesomeIcon icon={item.icon} className="catalog-icon" fixedWidth />
              <span className="truncate">{item.title}</span>
              {item.badge && <span className="chip side-badge">{item.badge}</span>}
            </NavLink>
            {item.menu}
          </li>
        ))}
      </ul>
    </nav>
  );
}
