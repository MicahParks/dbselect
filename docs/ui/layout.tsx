import "./docs.css";

import { faArrowLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowLeft";
import { faArrowRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRight";
import { faBars } from "@fortawesome/sharp-solid-svg-icons/faBars";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { useEffect, useRef, useState } from "react";
import { Link, NavLink, Outlet, useLocation } from "react-router";
import { groups, type Heading } from "virtual:docs/pages";

import { Icon } from "./icon";
import { href, located } from "./pages";
import { SearchButton, SearchDialog, useSearchShortcut } from "./search";

/** PAGE is the id of the page's own text, where the skip link lands. */
const PAGE = "docs-page";

/** FOLD_OPEN is where "On this page" under the page's head starts open: docs.css draws it open there too. */
const FOLD_OPEN = "(min-width: 40rem)";

/** SLACK is how far past where a followed heading lands the reading line sits, so a heading just followed is read. */
const SLACK = 8;

/** DocsLayout is a docs page inside the program's own frame: the page list, the page, and its headings. */
export function DocsLayout() {
  const { pathname, hash } = useLocation();
  const here = located(pathname);
  const [menu, setMenu] = useState(false);
  const [searching, setSearching] = useState(false);
  const sidebar = useRef<HTMLElement>(null);
  const drawer = useRef<HTMLElement>(null);

  // A page opened at a heading in a tab of its own is drawn after the browser looked for the heading.
  useEffect(() => {
    if (hash !== "") {
      document.getElementById(hash.slice(1))?.scrollIntoView();
    }
  }, [pathname, hash]);

  useEffect(() => {
    void import("@awesome.me/webawesome-pro/dist/components/drawer/drawer.js");
  }, []);

  // The page list is longer than its column: the current page is brought into the column's view, by scrolling
  // the column alone and never the window.
  useEffect(() => {
    const list = sidebar.current;
    const link = list?.querySelector('[aria-current="page"]');
    if (!list || !link) return;
    const box = list.getBoundingClientRect();
    const at = link.getBoundingClientRect();
    if (at.top < box.top || at.bottom > box.bottom) {
      list.scrollTop += at.top - box.top - (box.height - at.height) / 2;
    }
  }, [pathname]);

  useEffect(() => {
    if (!menu) return;
    const frame = requestAnimationFrame(() =>
      drawer.current?.querySelector('[aria-current="page"]')?.scrollIntoView({ block: "center" }),
    );
    return () => cancelAnimationFrame(frame);
  }, [menu]);

  useSearchShortcut(setSearching);

  if (!here) return null;
  const { page, previous, next } = here;
  return (
    <div className="docs">
      <a className="docs-skip" href={`#${PAGE}`}>
        Skip to the page
      </a>
      <wa-drawer
        ref={(element) => {
          drawer.current = element;
        }}
        label="Docs"
        placement="start"
        open={menu}
        onwa-after-hide={(event) => event.target === event.currentTarget && setMenu(false)}
      >
        <Nav onNavigate={() => setMenu(false)} />
      </wa-drawer>
      <SearchDialog open={searching} onClose={() => setSearching(false)} />
      <aside ref={sidebar} className="docs-sidebar">
        <SearchButton shortcut onClick={() => setSearching(true)} />
        <Nav />
      </aside>
      <main className="docs-main">
        <div className="docs-bar">
          <button type="button" className="docs-button" onClick={() => setMenu(true)}>
            <Icon icon={faBars} />
            Pages
          </button>
          <SearchButton onClick={() => setSearching(true)} />
        </div>
        <article id={PAGE} className="docs-article">
          <header className="docs-header">
            <p className="docs-eyebrow">{page.group}</p>
            <h1>{page.title}</h1>
            <p className="docs-lead">{page.description}</p>
          </header>
          <Fold key={page.slug} headings={page.headings} />
          <div className="docs-prose">
            <Outlet />
          </div>
          <nav className="docs-pager" aria-label="Previous and next page">
            {previous && (
              <Link className="docs-pager-link" to={href(previous.slug)} rel="prev">
                <span className="docs-pager-label">
                  <Icon icon={faArrowLeft} /> Previous
                </span>
                {previous.title}
              </Link>
            )}
            {next && (
              <Link className="docs-pager-link docs-pager-next" to={href(next.slug)} rel="next">
                <span className="docs-pager-label">
                  Next <Icon icon={faArrowRight} />
                </span>
                {next.title}
              </Link>
            )}
          </nav>
        </article>
      </main>
      <Contents headings={page.headings} />
    </div>
  );
}

function Nav({ onNavigate }: { onNavigate?: () => void }) {
  return (
    <nav className="docs-nav" aria-label="Docs">
      {groups.map((group) => (
        <div key={group.group}>
          <p className="docs-nav-group">{group.group}</p>
          <ul>
            {group.pages.map((page) => (
              <li key={page.slug}>
                <NavLink className="docs-nav-link" to={href(page.slug)} end onClick={onNavigate}>
                  {page.title}
                </NavLink>
              </li>
            ))}
          </ul>
        </div>
      ))}
    </nav>
  );
}

/**
 * useReading is the heading being read, and `follow`, which a link to a heading calls. A heading is read once
 * it is above the line a followed heading lands on. As the page nears its foot the line moves down the window,
 * since the last headings never reach the top. A heading just followed is the one read, wherever it landed,
 * until the reader moves the page.
 */
function useReading(headings: Heading[]) {
  const ids = headings.map((heading) => heading.id).join(" ");
  const { hash } = useLocation();
  const [reading, setReading] = useState<string>();
  const followed = useRef<string | undefined>(undefined);

  useEffect(() => {
    const list = ids ? ids.split(" ") : [];
    followed.current = list.includes(hash.slice(1)) ? hash.slice(1) : undefined;
    const update = () => {
      if (followed.current) return setReading(followed.current);
      const root = document.documentElement;
      const heads = list.flatMap((id) => document.getElementById(id) ?? []);
      const landing =
        (parseFloat(getComputedStyle(root).scrollPaddingTop) || 0) +
        (heads[0] ? parseFloat(getComputedStyle(heads[0]).scrollMarginTop) || 0 : 0);
      const left = root.scrollHeight - window.innerHeight - window.scrollY;
      const scrolls = root.scrollHeight > window.innerHeight;
      const line = Math.max(landing + SLACK, scrolls ? window.innerHeight - left : 0);
      setReading(heads.findLast((head) => head.getBoundingClientRect().top < line)?.id ?? list[0]);
    };
    const release = () => {
      followed.current = undefined;
    };
    update();
    const moves = ["wheel", "touchmove", "keydown", "pointerdown"] as const;
    for (const move of moves) window.addEventListener(move, release, { passive: true });
    window.addEventListener("scroll", update, { passive: true });
    window.addEventListener("resize", update);
    return () => {
      for (const move of moves) window.removeEventListener(move, release);
      window.removeEventListener("scroll", update);
      window.removeEventListener("resize", update);
    };
  }, [ids, hash]);

  const follow = (id: string) => {
    followed.current = id;
    setReading(id);
  };
  return { reading, follow };
}

function Headings({
  headings,
  reading,
  onFollow,
}: {
  headings: Heading[];
  reading?: string;
  onFollow?: (id: string) => void;
}) {
  return (
    <ul>
      {headings.map((heading) => (
        <li key={heading.id} className={heading.depth === 3 ? "docs-toc-sub" : undefined}>
          <a
            className="docs-toc-link"
            href={`#${heading.id}`}
            aria-current={heading.id === reading ? "location" : undefined}
            onClick={() => onFollow?.(heading.id)}
          >
            {heading.text}
          </a>
        </li>
      ))}
    </ul>
  );
}

/** Contents lists the page's headings in a column of their own and marks the one being read. */
function Contents({ headings }: { headings: Heading[] }) {
  const { reading, follow } = useReading(headings);
  if (headings.length < 2) return <aside className="docs-toc" />;
  return (
    <aside className="docs-toc">
      <nav aria-label="On this page">
        <p className="docs-nav-group">On this page</p>
        <Headings headings={headings} reading={reading} onFollow={follow} />
      </nav>
    </aside>
  );
}

/**
 * Fold is the page's headings under its head, where the window has no room for their column: closed on a phone,
 * open from FOLD_OPEN. Until the browser has run this, the stylesheet draws it open there, so nothing moves
 * when it does.
 */
function Fold({ headings }: { headings: Heading[] }) {
  const [open, setOpen] = useState(false);
  const [drawn, setDrawn] = useState(false);

  useEffect(() => {
    setOpen(matchMedia(FOLD_OPEN).matches);
    setDrawn(true);
  }, []);

  if (headings.length < 2) return null;
  return (
    <details
      className="docs-fold"
      open={open}
      data-auto={drawn ? undefined : ""}
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary>
        <Icon icon={faChevronRight} />
        On this page
      </summary>
      <nav aria-label="On this page">
        <Headings headings={headings} />
      </nav>
    </details>
  );
}
