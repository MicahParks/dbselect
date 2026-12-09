import { useEffect } from "react";
import { Link, useLocation } from "react-router";

import { SchemeButton } from "~/components/app-menu";
import { Wordmark } from "~/components/brand";

import { DocsLayout } from "../../../docs/ui/layout";
import { located, title } from "../../../docs/ui/pages";

/** Docs are the docs in a window of their own: the app's bar, the brand back to the app, and the pages. */
export default function Docs() {
  const { pathname } = useLocation();
  const page = located(pathname)?.page;

  useEffect(() => {
    if (page) document.title = title(page);
  }, [page]);

  return (
    <div className="docs-screen">
      <header className="appbar">
        <Link to="/" className="appbar-brand" aria-label="dbSelect">
          <Wordmark />
        </Link>
        <span className="chip chip-block">Docs</span>
        <div className="appbar-end">
          <SchemeButton />
        </div>
      </header>
      <DocsLayout />
    </div>
  );
}
