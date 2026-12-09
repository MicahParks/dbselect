import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import type MiniSearch from "minisearch";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useNavigate } from "react-router";
import type { Section } from "virtual:docs/search";

import { Icon } from "./icon";
import { href } from "./pages";

const RESULTS = 10;
const SNIPPET = 160;

type Hit = Section & { terms: string[] };

/**
 * SearchButton opens the search. `shortcut` adds the keys that open it too, for the page list's column: the
 * narrow window's bar, a phone's, names none.
 */
export function SearchButton({ onClick, shortcut }: { onClick: () => void; shortcut?: boolean }) {
  return (
    <button type="button" className="docs-button docs-search-button" onClick={onClick}>
      <Icon icon={faMagnifyingGlass} />
      <span>Search</span>
      {shortcut && <Shortcut />}
    </button>
  );
}

function Shortcut() {
  const [mac, setMac] = useState(false);
  useEffect(() => setMac(/Mac|iPhone|iPad/.test(navigator.platform)), []);
  return <kbd className="docs-kbd">{mac ? "⌘K" : "Ctrl K"}</kbd>;
}

/** useSearchShortcut opens the search on Ctrl+K (⌘K on a Mac), and on / outside a field. */
export function useSearchShortcut(setOpen: (open: boolean) => void) {
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement | null;
      const typing =
        !!target &&
        (target.isContentEditable || /^(INPUT|TEXTAREA|SELECT|WA-)/.test(target.tagName));
      if (
        (event.key === "k" && (event.ctrlKey || event.metaKey)) ||
        (event.key === "/" && !typing)
      ) {
        event.preventDefault();
        setOpen(true);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [setOpen]);
}

/** buildIndex loads the sections and MiniSearch, neither of which a page needs until the search opens. */
async function buildIndex() {
  const [{ default: Search }, { sections }] = await Promise.all([
    import("minisearch"),
    import("virtual:docs/search"),
  ]);
  const index = new Search<Section>({
    fields: ["page", "heading", "text"],
    storeFields: ["slug", "page", "heading", "anchor", "text"],
    searchOptions: {
      boost: { heading: 3, page: 2 },
      prefix: true,
      fuzzy: (term) => (term.length > 4 ? 0.2 : false),
      combineWith: "AND",
    },
  });
  index.addAll(sections);
  return index;
}

export function SearchDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const navigate = useNavigate();
  const [index, setIndex] = useState<MiniSearch<Section>>();
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);

  useEffect(() => {
    void import("@awesome.me/webawesome-pro/dist/components/dialog/dialog.js");
  }, []);

  useEffect(() => {
    if (open && !index) void buildIndex().then(setIndex);
  }, [open, index]);

  const hits = useMemo(
    () =>
      index && query.trim()
        ? (index.search(query).slice(0, RESULTS) as unknown as Hit[])
        : ([] as Hit[]),
    [index, query],
  );

  const go = (hit: Hit | undefined) => {
    if (!hit) return;
    onClose();
    void navigate(href(hit.slug) + (hit.anchor ? `#${hit.anchor}` : ""));
  };

  const onKeyDown = (event: React.KeyboardEvent) => {
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      const step = event.key === "ArrowDown" ? 1 : -1;
      setActive((at) => (hits.length ? (at + step + hits.length) % hits.length : 0));
    } else if (event.key === "Enter") {
      event.preventDefault();
      go(hits[active]);
    }
  };

  return (
    <wa-dialog
      className="docs-search"
      label="Search the docs"
      open={open}
      light-dismiss
      onwa-after-hide={(event) => event.target === event.currentTarget && onClose()}
    >
      <input
        // wa-dialog focuses its [autofocus] element as it opens, which React's autoFocus does not set.
        ref={(element) => element?.setAttribute("autofocus", "")}
        className="docs-search-input"
        type="search"
        placeholder="Search the docs"
        role="combobox"
        aria-label="Search the docs"
        aria-expanded={hits.length > 0}
        aria-controls="docs-search-results"
        aria-activedescendant={hits[active] ? `docs-hit-${active}` : undefined}
        value={query}
        onChange={(event) => {
          setQuery(event.target.value);
          setActive(0);
        }}
        onKeyDown={onKeyDown}
      />
      <ul id="docs-search-results" className="docs-hits" role="listbox" aria-label="Results">
        {hits.map((hit, i) => (
          <li
            key={hit.id}
            id={`docs-hit-${i}`}
            role="option"
            aria-selected={i === active}
            className="docs-hit"
            onMouseMove={() => setActive(i)}
            onClick={() => go(hit)}
          >
            <span className="docs-hit-where">
              {hit.page}
              {hit.heading && ` › ${hit.heading}`}
            </span>
            <span className="docs-hit-text">{snippet(hit.text, hit.terms)}</span>
          </li>
        ))}
      </ul>
      <p className="docs-search-status" role="status">
        {!query.trim()
          ? "Type a word or two. ↑ and ↓ move, Enter opens, Esc closes."
          : !index
            ? "Loading the index…"
            : hits.length === 0
              ? `Nothing matches “${query.trim()}”.`
              : null}
      </p>
    </wa-dialog>
  );
}

/** snippet is the text around the first term found, each term marked. */
function snippet(text: string, terms: string[]): ReactNode[] {
  const lower = text.toLowerCase();
  const first = Math.min(
    ...terms.map((term) => lower.indexOf(term.toLowerCase())).filter((at) => at >= 0),
    text.length,
  );
  const start = first === text.length ? 0 : Math.max(0, first - SNIPPET / 3);
  const end = Math.min(text.length, start + SNIPPET);
  const excerpt = (start > 0 ? "…" : "") + text.slice(start, end) + (end < text.length ? "…" : "");
  if (terms.length === 0) return [excerpt];
  const pattern = new RegExp(
    `(${terms.map((term) => term.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|")})`,
    "gi",
  );
  return excerpt
    .split(pattern)
    .map((part, i) => (i % 2 === 1 ? <mark key={i}>{part}</mark> : part));
}
