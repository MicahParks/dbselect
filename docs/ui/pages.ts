import { useMatches } from "react-router";

import groups from "../pages.json";

export type DocsPage = { slug: string; title: string; description: string };
export type DocsGroup = { group: string; pages: DocsPage[] };

export type Heading = { depth: 2 | 3; id: string; text: string };

/** Picture is a shot in one scheme: `src` its largest file built in, `srcSet` every file built in by its width. */
type Picture = { src: string; srcSet: string };

/**
 * Shot is a screenshot a page names: its size in CSS pixels, how many of `src`'s pixels draw one of them, its pins
 * by percent of the picture, and its files.
 */
export type Shot = {
  width: number;
  height: number;
  scale: number;
  pins?: Record<string, [number, number]>;
  light: Picture;
  dark: Picture;
};

/** Own is what a page's module holds beside its text, as its route's `handle`: no other page loads it. */
type Own = { headings: Heading[]; shots: Record<string, Shot | undefined> };

const NOTHING: Own = { headings: [], shots: {} };

/** useOwn is the open page's headings and shots. */
export function useOwn() {
  return (useMatches().at(-1)?.handle as Own | undefined) ?? NOTHING;
}

export const GROUPS: DocsGroup[] = groups;

export const PAGES = GROUPS.flatMap((group) =>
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
