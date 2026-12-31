import type { IconDefinition } from "@fortawesome/sharp-solid-svg-icons";
import { faChartSimple } from "@fortawesome/sharp-solid-svg-icons/faChartSimple";
import { faCircleInfo } from "@fortawesome/sharp-solid-svg-icons/faCircleInfo";
import { faGear } from "@fortawesome/sharp-solid-svg-icons/faGear";
import { faMicrochipAi } from "@fortawesome/sharp-solid-svg-icons/faMicrochipAi";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import {
  cloneElement,
  isValidElement,
  useEffect,
  type ComponentProps,
  type ReactNode,
} from "react";
import { Link } from "react-router";

import { Icon } from "./icon";
import { DATABASES, href, PAGES } from "./pages";
import { Shot } from "./shot";

/**
 * callout is a passage set apart from the text around it, in one of two kinds: a Note, what is worth knowing
 * here, and a Warning, what loses data or shows a secret.
 */
function callout(kind: "Note" | "Warning", icon: IconDefinition) {
  return function Callout({ children }: { children: ReactNode }) {
    return (
      <aside
        className={kind === "Warning" ? "docs-note docs-warning" : "docs-note"}
        aria-label={kind}
      >
        <Icon icon={icon} />
        <div>{children}</div>
      </aside>
    );
  };
}

/** TASKS are what a reader opens the docs to do, each with the page that says how. */
const TASKS: { slug: string; icon: IconDefinition; title: string; text: string }[] = [
  {
    slug: "connecting",
    icon: faPlug,
    title: "Connect to a database",
    text: "Fields, a URL, or a file; SSH tunnels and TLS.",
  },
  {
    slug: "tables",
    icon: faTable,
    title: "Browse and edit tables",
    text: "Filter, sort, stage edits, and commit them together.",
  },
  {
    slug: "sql-editor",
    icon: faTerminal,
    title: "Write and run SQL",
    text: "Completion, query plans, and a transaction a tab.",
  },
  {
    slug: "charts",
    icon: faChartSimple,
    title: "Chart a result",
    text: "Charts from a query, and dashboards of them.",
  },
  {
    slug: "ai-clients",
    icon: faMicrochipAi,
    title: "Let an AI client in",
    text: "Read-only or read and write, a connection at a time.",
  },
  {
    slug: "settings",
    icon: faGear,
    title: "Change the settings",
    text: "Limits and timeouts, privacy, export and import.",
  },
];

/** TaskCards are the docs' way in: a card a task, each a link to its page. */
function TaskCards() {
  return (
    <ul className="docs-cards">
      {TASKS.map((task) => (
        <li key={task.slug}>
          <Link className="docs-card" to={href(task.slug)}>
            <Icon icon={task.icon} />
            <span className="docs-card-title">{task.title}</span>
            <span className="docs-card-text">{task.text}</span>
          </Link>
        </li>
      ))}
    </ul>
  );
}

/** DatabaseList is every database's page as a row of links, from the page list: no page lists them by hand. */
function DatabaseList() {
  return (
    <nav aria-label="Databases">
      <ul className="docs-databases">
        {PAGES.filter((page) => page.group === DATABASES).map((page) => (
          <li key={page.slug}>
            <Link to={href(page.slug)}>{page.title}</Link>
          </li>
        ))}
      </ul>
    </nav>
  );
}

function Kbd({ children }: { children: ReactNode }) {
  return <kbd className="docs-kbd">{children}</kbd>;
}

function Anchor({ href = "", children, ...rest }: ComponentProps<"a">) {
  if (href.startsWith("/")) {
    return (
      <Link to={href} {...rest}>
        {children}
      </Link>
    );
  }
  if (href.startsWith("#")) {
    return (
      <a href={href} {...rest}>
        {children}
      </a>
    );
  }
  return (
    <a href={href} target="_blank" rel="noreferrer" {...rest}>
      {children}
    </a>
  );
}

function heading(Tag: "h2" | "h3") {
  return function Heading({ id, children }: ComponentProps<"h2">) {
    return (
      <Tag id={id}>
        {children}
        <a className="docs-anchor" href={`#${id}`} aria-label="Link to this section">
          #
        </a>
      </Tag>
    );
  };
}

/** Table is a table in a box that scrolls sideways where the table is wider, which the keyboard can reach. */
function Table(props: ComponentProps<"table">) {
  return (
    <div className="docs-table" tabIndex={0}>
      <table {...props} />
    </div>
  );
}

/** written is a block of code as its text, without the line break that ends it: what the copy button copies. */
function written(node: ReactNode): string {
  if (typeof node === "string") return node;
  if (Array.isArray(node)) return node.map(written).join("");
  if (isValidElement<{ children?: ReactNode }>(node)) return written(node.props.children);
  return "";
}

/** SHELL is the class of a block that holds a shell command, the one kind of block whose lines wrap. */
const SHELL = "language-sh";

/**
 * words is a shell command with each of its words held together, so that a line wraps between two words and
 * never after the hyphens that begin a flag. A word longer than the line still breaks inside itself.
 */
function words(command: string) {
  return command.split(/(\s+)/).map((part, i) =>
    part.trim() === "" ? (
      part
    ) : (
      <span key={i} className="docs-word">
        {part}
      </span>
    ),
  );
}

/** Pre is a block of code the keyboard can reach and scroll, with a button that copies it. */
function Pre({ children, ...props }: ComponentProps<"pre">) {
  useEffect(() => {
    void import("@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js");
  }, []);
  const text = written(children);
  const shell =
    isValidElement<ComponentProps<"code">>(children) && children.props.className === SHELL;
  return (
    <div className="docs-pre">
      <pre tabIndex={0} {...props}>
        {shell ? cloneElement(children, undefined, words(text)) : children}
      </pre>
      <wa-copy-button
        value={text.replace(/\n$/, "")}
        copy-label="Copy"
        tooltip-placement="left"
      ></wa-copy-button>
    </div>
  );
}

const COMPONENTS = {
  a: Anchor,
  h2: heading("h2"),
  h3: heading("h3"),
  pre: Pre,
  table: Table,
  Note: callout("Note", faCircleInfo),
  Warning: callout("Warning", faTriangleExclamation),
  Shot,
  TaskCards,
  DatabaseList,
  Kbd,
};

/**
 * useMDXComponents is MDX's provider: every page gets these without importing them. CapabilityTable is not one, since
 * its data is as heavy as a page: the build imports it into the pages that draw it.
 */
export function useMDXComponents() {
  return COMPONENTS;
}
