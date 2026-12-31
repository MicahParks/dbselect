import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import {
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { useLocation } from "react-router";

import { own } from "~/lib/events";
import { listenerSet } from "~/lib/listeners";
import { grouped, search } from "./palette-search";

/** Command is one thing the command palette finds and does: a table to open, a screen to go to, an action. */
export interface Command {
  id: string;
  /** group is the heading the command is listed under. */
  group: string;
  label: string;
  /** detail follows the label quietly: a schema, a shortcut, where it goes. */
  detail?: string;
  icon?: IconDefinition;
  /** keywords find the command beside its label and detail. */
  keywords?: string;
  run: () => void;
}

// What is on screen says what can be found: each source is asked when the palette opens.
const sources = new Set<{ current: () => Command[] }>();
let open = false;
const listeners = listenerSet();

function setOpen(next: boolean) {
  open = next;
  listeners.notify();
}

/** openPalette opens the command palette from anywhere. */
export function openPalette() {
  setOpen(true);
}

/**
 * useCommands offers commands to the palette for as long as the caller is drawn. `commands` is called when the
 * palette opens, so it costs nothing until then.
 */
export function useCommands(commands: () => Command[]) {
  const source = useRef(commands);
  source.current = commands;
  useEffect(() => {
    sources.add(source);
    return () => {
      sources.delete(source);
    };
  }, []);
}

/** paletteKey is the palette's shortcut as this machine's keyboard writes it. */
export function paletteKey(): string {
  return typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform)
    ? "⌘K"
    : "Ctrl K";
}

/** afterPalette runs once the palette has gone and given the focus back, for a command that moves the focus itself. */
export function afterPalette(run: () => void) {
  document
    .querySelector(".palette")
    ?.addEventListener("wa-after-hide", () => setTimeout(run), { once: true });
}

/**
 * Palette is the command palette, the root's: Ctrl+K, or Ctrl+P, from anywhere, or the search button of a
 * screen's top bar. It finds what the screen offers by name, so nothing has to be looked for in a menu.
 */
export function Palette() {
  const shown = useSyncExternalStore(
    listeners.subscribe,
    () => open,
    () => false,
  );
  // The dialog stays drawn while it closes, and is made afresh by each opening.
  const [drawn, setDrawn] = useState(false);
  useEffect(() => {
    if (shown) setDrawn(true);
  }, [shown]);
  // The docs' window has a search of its own on the same key.
  const docs = useLocation().pathname.startsWith("/docs");
  // Before the first paint, so the shortcut works from the moment a screen is seen.
  useLayoutEffect(() => {
    if (docs) {
      return;
    }
    const onKey = (event: KeyboardEvent) => {
      const key = event.key.toLowerCase();
      if ((event.ctrlKey || event.metaKey) && !event.altKey && (key === "k" || key === "p")) {
        event.preventDefault();
        setOpen(!open);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [docs]);
  if (!drawn) {
    return null;
  }
  return <PaletteDialog open={shown} onGone={() => setDrawn(false)} />;
}

function PaletteDialog({ open: shown, onGone }: { open: boolean; onGone: () => void }) {
  const uid = useId();
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const [text, setText] = useState("");
  const [at, setAt] = useState(0);
  const commands = useMemo(() => [...sources].flatMap((source) => source.current()), []);
  const found = useMemo(() => search(commands, text), [commands, text]);
  const groups = useMemo(() => grouped(found), [found]);
  const flat = groups.flatMap((g) => g.commands);
  const chosen = flat[Math.min(at, flat.length - 1)];

  useEffect(() => {
    const frame = requestAnimationFrame(() => input.current?.focus());
    return () => cancelAnimationFrame(frame);
  }, []);
  useEffect(() => {
    list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
  }, [at, text]);

  const run = (command: Command | undefined) => {
    if (!command) {
      return;
    }
    setOpen(false);
    command.run();
  };
  const optionId = (command: Command) => `${uid}${command.id}`;

  return (
    <wa-dialog
      className="palette"
      label="Search"
      without-header
      light-dismiss
      open={shown}
      onwa-hide={own(() => setOpen(false))}
      onwa-after-hide={own(onGone)}
    >
      <div className="palette-field">
        <FontAwesomeIcon icon={faMagnifyingGlass} />
        <input
          ref={input}
          className="palette-input"
          type="text"
          role="combobox"
          aria-label="Search tables, queries, and actions"
          aria-expanded="true"
          aria-controls={`${uid}list`}
          aria-activedescendant={chosen ? optionId(chosen) : undefined}
          aria-autocomplete="list"
          autoComplete="off"
          spellCheck={false}
          placeholder="Search…"
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            setAt(0);
          }}
          onKeyDown={(e) => {
            if (e.key === "ArrowDown") {
              e.preventDefault();
              setAt((i) =>
                flat.length === 0 ? 0 : (Math.min(i, flat.length - 1) + 1) % flat.length,
              );
            } else if (e.key === "ArrowUp") {
              e.preventDefault();
              setAt((i) =>
                flat.length === 0
                  ? 0
                  : (Math.min(i, flat.length - 1) - 1 + flat.length) % flat.length,
              );
            } else if (e.key === "Enter") {
              e.preventDefault();
              run(chosen);
            }
          }}
        />
        <kbd>Esc</kbd>
      </div>
      <ul ref={list} id={`${uid}list`} role="listbox" aria-label="Results" className="palette-list">
        {groups.map((group) => (
          <li key={group.group} role="presentation">
            <div className="eyebrow palette-group">{group.group}</div>
            <ul role="group" aria-label={group.group}>
              {group.commands.map((command) => (
                <li
                  key={command.id}
                  id={optionId(command)}
                  role="option"
                  aria-selected={command === chosen}
                  className="palette-option"
                  onPointerMove={() => setAt(flat.indexOf(command))}
                  onClick={() => run(command)}
                >
                  {command.icon ? (
                    <FontAwesomeIcon icon={command.icon} fixedWidth className="palette-icon" />
                  ) : (
                    <span className="palette-icon" />
                  )}
                  <span className="palette-label truncate">{command.label}</span>
                  {command.detail && (
                    <span className="palette-detail truncate">{command.detail}</span>
                  )}
                </li>
              ))}
            </ul>
          </li>
        ))}
        {flat.length === 0 && (
          <li role="presentation" className="palette-none text-quiet">
            Nothing matches “{text}”.
          </li>
        )}
      </ul>
      <div className="palette-foot text-quiet">
        <span>
          <kbd>↑</kbd> <kbd>↓</kbd> to move
        </span>
        <span>
          <kbd>Enter</kbd> to open
        </span>
      </div>
    </wa-dialog>
  );
}
