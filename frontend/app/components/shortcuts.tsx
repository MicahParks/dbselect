import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { useSyncExternalStore } from "react";

import { own } from "~/lib/events";
import { listenerSet } from "~/lib/listeners";

// The one shortcuts dialog is the root's; the app's menu and the command palette open it.
let open = false;
const listeners = listenerSet();

function setOpen(next: boolean) {
  open = next;
  listeners.notify();
}

/** openShortcuts opens the keyboard shortcuts from anywhere. */
export function openShortcuts() {
  setOpen(true);
}

const GROUPS: { title: string; keys: [string[], string][] }[] = [
  {
    title: "Everywhere",
    keys: [
      [["Ctrl", "K"], "Search tables, queries, and actions"],
      [["Ctrl", "P"], "The same search"],
      [["Ctrl", "O"], "Open files"],
    ],
  },
  {
    title: "Query editor",
    keys: [
      [["Ctrl", "Enter"], "Run the selection, or the statement at the cursor"],
      [["Ctrl", "Shift", "Enter"], "Run every statement"],
      [["Enter"], "In a parameter's value: run again"],
      [["Ctrl", "S"], "Save the query"],
      [["Shift", "Alt", "F"], "Format the selection, or everything"],
      [["Ctrl", "Space"], "Complete a name; on a *, expand it to columns"],
      [["Tab"], "Take a snippet, and go to its next place"],
      [["Shift", "Tab"], "Back to a snippet's place before"],
      [["Ctrl", "F"], "Find and replace, along the editor's top"],
      [["Ctrl", "/"], "Comment or uncomment"],
    ],
  },
  {
    title: "Debugger",
    keys: [
      [["F9"], "In a routine's source, set or remove the line's breakpoint"],
      [["F5"], "Start debugging the routine; while it is paused, continue"],
      [["F10"], "Step over"],
      [["F11"], "Step into, which full screen gives up while a routine is debugged"],
      [["Shift", "F11"], "Step out"],
      [["Shift", "F5"], "Stop"],
      [["Enter"], "On a variable, set its value"],
    ],
  },
  {
    title: "Pipeline stages",
    keys: [
      [["Alt", "Up"], "On a stage's grip, move it up"],
      [["Alt", "Down"], "On a stage's grip, move it down"],
    ],
  },
  {
    title: "Tables",
    keys: [
      [["Ctrl", "S"], "Commit the pending changes, or apply the structure's"],
      [["Ctrl", "G"], "Go to a row of a file by its number"],
      [["Right click"], "A cell's menu: view, edit, copy, filter"],
      [["Middle click"], "Close a tab"],
    ],
  },
  {
    title: "Charts and dashboards",
    keys: [[["Ctrl", "S"], "Save the chart, or the dashboard's changes"]],
  },
  {
    title: "ER diagram",
    keys: [
      [["Arrow keys"], "Pan"],
      [["+"], "Zoom in"],
      [["-"], "Zoom out"],
      [["0"], "Fit to pane"],
      [["N"], "In Design, add a table"],
      [["F"], "In Design, draw a foreign key from the column in focus"],
      [["Delete"], "In Design, drop the table, column, or key in focus"],
      [["Ctrl", "Z"], "In Design, undo a step"],
      [["Ctrl", "Shift", "Z"], "In Design, redo it"],
    ],
  },
  {
    title: "Dependency graph",
    keys: [
      [["Arrow keys"], "Go to the nearest box that way"],
      [["Shift", "←"], "Read what uses the box, or hide it"],
      [["Shift", "→"], "Read what the box uses, or hide it"],
      [["Enter"], "Choose the box, to read its lists beside the graph"],
      [["O"], "Open the table, the view, or the routine"],
      [["Home"], "Go back to the box the graph is of"],
      [["+"], "Zoom in"],
      [["-"], "Zoom out"],
      [["0"], "Fit to pane"],
    ],
  },
];

/** ShortcutsDialog lists the keys the app answers to. On a Mac, Ctrl is Cmd. */
export function ShortcutsDialog() {
  const shown = useSyncExternalStore(
    listeners.subscribe,
    () => open,
    () => false,
  );
  return (
    <wa-dialog
      label="Keyboard shortcuts"
      className="shortcuts"
      light-dismiss
      open={shown}
      onwa-after-hide={own(() => setOpen(false))}
    >
      <div className="wa-stack wa-gap-l">
        {GROUPS.map((group) => (
          <section key={group.title} className="wa-stack wa-gap-xs">
            <h3 className="eyebrow">{group.title}</h3>
            <dl className="shortcut-list">
              {group.keys.map(([keys, does]) => (
                <div key={does} className="shortcut">
                  <dt>
                    {keys.map((key) => (
                      <kbd key={key}>{key}</kbd>
                    ))}
                  </dt>
                  <dd>{does}</dd>
                </div>
              ))}
            </dl>
          </section>
        ))}
        <p className="form-note text-quiet">On a Mac, Ctrl is Cmd.</p>
      </div>
    </wa-dialog>
  );
}
