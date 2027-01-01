import {
  autocompletion,
  closeBrackets,
  closeBracketsKeymap,
  closeCompletion,
  completionKeymap,
  type CompletionSource,
} from "@codemirror/autocomplete";
import {
  defaultKeymap,
  history,
  historyKeymap,
  indentWithTab,
  isolateHistory,
  redo,
  undo,
} from "@codemirror/commands";
import {
  keywordCompletionSource,
  schemaCompletionSource,
  type SQLNamespace,
} from "@codemirror/lang-sql";
import { indentOnInput } from "@codemirror/language";
import { searchKeymap } from "@codemirror/search";
import { Compartment, EditorSelection, EditorState, type Extension } from "@codemirror/state";
import {
  EditorView,
  highlightActiveLine,
  highlightActiveLineGutter,
  keymap,
  placeholder as placeholderExt,
} from "@codemirror/view";
import { useEffect, useImperativeHandle, useMemo, useRef, useState, type Ref } from "react";

import { breakpointGutter, gutterShows, type GutterState } from "~/debug/gutter";
import { changeBetween, codePointIndex, sameSpot, type Change } from "~/lib/text";
import type { OfferedSnippet } from "./built-in-snippets";
import { sqlDialect } from "./dialects";
import { formatSql } from "./format";
import {
  elsewhere,
  endPlaces,
  expandAtCursor,
  helperSources,
  helperState,
  insertSnippet,
  nextPlace,
  tellStatus,
  type Helpers,
  type HelperStatus,
  statementText,
} from "./helpers";
import { mongodb, type MongoCatalog } from "./mongodb";
import { redis, redisDialect, type Keyspace } from "./redis";
import { sqlHighlighting } from "./theme";
import { clipMark, common, createView, setErrorMark, type ErrorMark } from "./view";

/** RunTarget is what a run sends: the selection, or the document with the statement at cursor named. */
export interface RunTarget {
  text: string;
  /** offset is where text starts in the document, in UTF-16 units. */
  offset: number;
  /** cursor runs only the statement at this code point offset of text. */
  cursor?: number;
}

export interface SqlEditorHandle {
  /** runTarget is the selection, else the statement at the cursor, or with all the whole document. */
  runTarget(all: boolean): RunTarget;
  /** statement is the selection, else the text of the statement at the cursor. */
  statement(): string;
  /** format lays out the selection, or the whole document when nothing is selected, as one step to undo. It throws on text that cannot be read. */
  format(): void;
  /** expandStar writes the columns of the * at the cursor, or answers with the table that is not known. */
  expandStar(): { unknown?: string } | undefined;
  insertSnippet(snippet: OfferedSnippet): void;
  /** nextPlace and endPlaces are a snippet's Tab and Escape. */
  nextPlace(): void;
  endPlaces(): void;
  selection(): string;
  /** insert writes text over the selection, or at the cursor, and leaves the cursor after it. */
  insert(text: string): void;
  setValue(value: string): void;
  reveal(at: number): void;
  /** revealLine brings a line into sight and puts the cursor on it. */
  revealLine(line: number): void;
  focus(): void;
  /**
   * splice is a change made in a part of the text drawn elsewhere, with the cursor it leaves and what typed it. The
   * three go together: a cursor set apart would end the step the history joins keys into.
   */
  splice(change: Change, cursor: number, event: string): void;
  /** rewrite makes the text another by the smallest change, as one step to undo. */
  rewrite(value: string): void;
  undo(): void;
  redo(): void;
  /** cursor and setCursor are where a run finds its statement. */
  cursor(): number;
  setCursor(at: number): void;
}

/**
 * languageOf is the editor's language for an engine's dialect, with what its empty editor shows and its name: the
 * MongoDB console's, Redis's commands, else SQL.
 */
function languageOf(
  dialect: string,
  schema?: SQLNamespace,
  otherSchemas?: CompletionSource,
  catalog?: MongoCatalog,
  keyspace?: Keyspace,
  commands?: CompletionSource,
  helpers?: Extension,
): Extension {
  const named = (language: Extension, shown: string, label: string) => [
    language,
    placeholderExt(shown),
    EditorView.contentAttributes.of({ "aria-label": label }),
  ];
  if (dialect === "MongoDB") {
    return named(mongodb(catalog), "db.collection.find({})", "MongoDB editor");
  }
  if (dialect === redisDialect) {
    return named(redis(keyspace), "GET …", "Command editor");
  }
  const spoken = sqlDialect(dialect);
  const names = [
    schema ? schemaCompletionSource({ dialect: spoken, schema }) : undefined,
    keywordCompletionSource(spoken, true),
    otherSchemas,
    commands,
  ].filter((source) => source !== undefined);
  return named(
    [
      spoken.language,
      names.map((source) =>
        spoken.language.data.of({ autocomplete: helpers ? elsewhere(source) : source }),
      ),
      helpers ?? [],
    ],
    "SELECT …",
    "SQL editor",
  );
}

interface SqlEditorProps {
  ref?: Ref<SqlEditorHandle>;
  /** dialect names CodeMirror's SQL dialect, or Redis's commands, formatDialect sql-formatter's: EngineTraits'. */
  dialect: string;
  formatDialect: string;
  value: string;
  onChange: (value: string) => void;
  /** onRun is Run, or with all Run all. */
  onRun: (all: boolean) => void;
  /** onFormat is the editor's own shortcut asking for format(), so a failure is the caller's to show. */
  onFormat: () => void;
  /** onSave is Ctrl+S: the tab's saved query overwritten, or one saved. */
  onSave: () => void;
  schema?: SQLNamespace;
  /** otherSchemas completes the relations schema leaves to their schemas' own lists, each with its schema. */
  otherSchemas?: CompletionSource;
  /** commands completes those of the engine's own client. */
  commands?: CompletionSource;
  /** catalog completes the MongoDB console's names, in place of schema. */
  catalog?: MongoCatalog;
  /** keyspace is what Redis's completion asks the connection for. */
  keyspace?: Keyspace;
  /** helpers are offered beside the names, and marked, in SQL. */
  helpers?: Helpers;
  onHelperStatus?: (status: HelperStatus) => void;
  errorMark?: ErrorMark | null;
  autoFocus?: boolean;
  /** readOnly is an editor whose text is read, selected, and copied, and not typed over. */
  readOnly?: boolean;
  /**
   * gutter draws the source's breakpoints and the line a debugged routine stands on. An editor has the gutter from
   * its start or not at all. onBreakpoint asks for a line's to be set or removed, and onBreakpointLines says where
   * an edit carried them.
   */
  gutter?: GutterState;
  onBreakpoint?: (line: number) => void;
  onBreakpointLines?: (lines: Map<string, number>) => void;
}

export function SqlEditor({
  ref,
  dialect,
  formatDialect,
  value,
  onChange,
  onRun,
  onFormat,
  onSave,
  schema,
  otherSchemas,
  commands,
  catalog,
  keyspace,
  helpers,
  onHelperStatus,
  errorMark,
  autoFocus,
  readOnly = false,
  gutter,
  onBreakpoint,
  onBreakpointLines,
}: SqlEditorProps) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const callbacks = useRef({
    onChange,
    onRun,
    onFormat,
    onSave,
    onHelperStatus,
    onBreakpoint,
    onBreakpointLines,
  });
  callbacks.current = {
    onChange,
    onRun,
    onFormat,
    onSave,
    onHelperStatus,
    onBreakpoint,
    onBreakpointLines,
  };
  const stood = useRef<number | undefined>(undefined);
  const language = useRef(new Compartment());
  const [told] = useState(() => tellStatus((status) => callbacks.current.onHelperStatus?.(status)));
  const help = useMemo(
    () => (helpers ? [helperState, helperSources(helpers), told] : undefined),
    [helpers, told],
  );

  useEffect(() => {
    const extensions: Extension[] = [
      gutter
        ? breakpointGutter(
            (line) => callbacks.current.onBreakpoint?.(line),
            (lines) => callbacks.current.onBreakpointLines?.(lines),
          )
        : [],
      ...common,
      highlightActiveLineGutter(),
      history(),
      indentOnInput(),
      closeBrackets(),
      autocompletion(),
      highlightActiveLine(),
      sqlHighlighting,
      EditorState.readOnly.of(readOnly),
      language.current.of(
        languageOf(dialect, schema, otherSchemas, catalog, keyspace, commands, help),
      ),
      keymap.of([
        { key: "Mod-Enter", run: () => (callbacks.current.onRun(false), true) },
        { key: "Mod-Shift-Enter", run: () => (callbacks.current.onRun(true), true) },
        { key: "Shift-Alt-f", run: () => (callbacks.current.onFormat(), true) },
        { key: "Mod-s", run: () => (callbacks.current.onSave(), true), preventDefault: true },
        ...closeBracketsKeymap,
        ...defaultKeymap,
        ...searchKeymap,
        ...historyKeymap,
        ...completionKeymap,
        indentWithTab,
      ]),
      EditorView.updateListener.of((update) => {
        if (update.docChanged) {
          callbacks.current.onChange(update.state.doc.toString());
        }
      }),
    ];
    const v = createView(host.current!, value, extensions);
    view.current = v;
    stood.current = undefined;
    if (autoFocus) {
      v.focus();
    }
    return () => {
      v.destroy();
      view.current = null;
    };
    // The editor owns its document after mount; later `value` props are applied through setValue.
  }, []);

  useEffect(() => {
    view.current?.dispatch({
      effects: language.current.reconfigure(
        languageOf(dialect, schema, otherSchemas, catalog, keyspace, commands, help),
      ),
    });
  }, [schema, otherSchemas, catalog, dialect, keyspace, commands, help]);

  useEffect(() => {
    if (view.current && gutter) {
      // The line a run comes to stand on is brought into sight once, and left where the customer scrolls after.
      const line = gutter.stand?.line;
      gutterShows(view.current, gutter, line !== undefined && line !== stood.current);
      stood.current = line;
    }
  }, [gutter]);

  useEffect(() => {
    const v = view.current;
    if (!v) {
      return;
    }
    const mark = clipMark(v, errorMark);
    v.dispatch({
      effects: setErrorMark.of(mark),
      ...(mark ? { scrollIntoView: true, selection: { anchor: mark.from } } : {}),
    });
  }, [errorMark]);

  useImperativeHandle(ref, () => ({
    runTarget(all) {
      const v = view.current;
      if (!v) {
        return { text: "", offset: 0 };
      }
      // A run is not a pick: the list of completions would hang over the results it is about to show.
      closeCompletion(v);
      const { from, to, head } = v.state.selection.main;
      if (from !== to) {
        return { text: v.state.sliceDoc(from, to), offset: from };
      }
      const text = v.state.doc.toString();
      return all ? { text, offset: 0 } : { text, offset: 0, cursor: codePointIndex(text, head) };
    },
    statement() {
      const state = view.current?.state;
      if (!state) {
        return "";
      }
      const { from, to, head } = state.selection.main;
      return from === to ? statementText(state, head) : state.sliceDoc(from, to);
    },
    format() {
      const v = view.current;
      if (!v) {
        return;
      }
      const { from, to, head } = v.state.selection.main;
      const all = from === to;
      const range = all ? { from: 0, to: v.state.doc.length } : { from, to };
      const text = v.state.sliceDoc(range.from, range.to);
      const formatted = formatSql(text, formatDialect);
      if (formatted === text) {
        return;
      }
      v.dispatch({
        changes: { ...range, insert: formatted },
        selection: all
          ? { anchor: sameSpot(text, formatted, head) }
          : { anchor: range.from, head: range.from + formatted.length },
        scrollIntoView: true,
        userEvent: "input.format",
      });
    },
    expandStar: () => (view.current ? expandAtCursor(view.current) : undefined),
    insertSnippet: (snippet) => view.current && insertSnippet(view.current, snippet),
    nextPlace: () => view.current && nextPlace(view.current),
    endPlaces: () => view.current && endPlaces(view.current),
    selection() {
      const state = view.current?.state;
      return state ? state.sliceDoc(state.selection.main.from, state.selection.main.to) : "";
    },
    insert(text) {
      const v = view.current;
      if (v) {
        v.dispatch({ ...v.state.replaceSelection(text), userEvent: "input" });
        v.focus();
      }
    },
    setValue(next) {
      const v = view.current;
      if (v && v.state.doc.toString() !== next) {
        v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: next } });
      }
    },
    reveal(at) {
      const v = view.current;
      if (!v) {
        return;
      }
      v.dispatch({
        selection: { anchor: Math.min(at, v.state.doc.length) },
        scrollIntoView: true,
      });
      v.focus();
    },
    revealLine(line) {
      const v = view.current;
      if (v) {
        const at = v.state.doc.line(Math.min(Math.max(line, 1), v.state.doc.lines)).from;
        v.dispatch({
          selection: { anchor: at },
          effects: EditorView.scrollIntoView(at, { y: "center" }),
        });
      }
    },
    focus() {
      view.current?.focus();
    },
    splice(change, cursor, userEvent) {
      view.current?.dispatch({ changes: change, selection: { anchor: cursor }, userEvent });
    },
    rewrite(next) {
      const v = view.current;
      const now = v?.state.doc.toString();
      if (v && now !== undefined && now !== next) {
        v.dispatch({
          changes: changeBetween(now, next),
          annotations: isolateHistory.of("full"),
          userEvent: "input.rewrite",
        });
      }
    },
    undo: () => void (view.current && undo(view.current)),
    redo: () => void (view.current && redo(view.current)),
    cursor: () => view.current?.state.selection.main.head ?? 0,
    setCursor(at) {
      const v = view.current;
      const anchor = Math.min(at, v?.state.doc.length ?? 0);
      if (v && !v.state.selection.eq(EditorSelection.single(anchor))) {
        v.dispatch({ selection: { anchor } });
      }
    },
  }));

  return <div ref={host} className="sql-editor" />;
}
