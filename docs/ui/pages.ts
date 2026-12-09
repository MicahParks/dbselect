import { groups } from "virtual:docs/pages";

export const PAGES = groups.flatMap((group) =>
  group.pages.map((page) => ({ ...page, group: group.group })),
);

/** DATABASES is the group whose every page is a database's own. */
export const DATABASES = "Databases";

export function href(slug: string) {
  return slug ? `/docs/${slug}` : "/docs";
}

/** located is the page at a pathname, with the pages before and after it, or none outside the docs. */
export function located(pathname: string) {
  const slug = pathname.replace(/^\/docs\/?/, "").replace(/\/$/, "");
  const index = PAGES.findIndex((page) => page.slug === slug);
  if (index < 0) return undefined;
  return { page: PAGES[index]!, previous: PAGES[index - 1], next: PAGES[index + 1] };
}

/**
 * title is a docs page's title as a browser tab and a search result show it. A database's page is titled for what
 * dbSelect is to that database, its client; the page's own heading stays the database's name.
 */
export function title(page: (typeof PAGES)[number]) {
  return `${page.title}${page.group === DATABASES ? " client" : ""} · dbSelect docs`;
}
