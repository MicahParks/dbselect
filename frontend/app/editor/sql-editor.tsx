import {
  autocompletion,
  closeBrackets,
  closeBracketsKeymap,
  closeCompletion,
  completionKeymap,
  type CompletionSource,
} from "@codemirror/autocomplete";
import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import {
  MariaSQL,
  MSSQL,
  MySQL,
  PLSQL,
  PostgreSQL,
  SQLite,
  StandardSQL,
  sql,
  type SQLDialect,
  type SQLNamespace,
} from "@codemirror/lang-sql";
import { indentOnInput } from "@codemirror/language";
import { searchKeymap } from "@codemirror/search";
import { Compartment, type Extension } from "@codemirror/state";
import {
  EditorView,
  highlightActiveLine,
  highlightActiveLineGutter,
  keymap,
  placeholder as placeholderExt,
} from "@codemirror/view";
import { useEffect, useImperativeHandle, useRef, type Ref } from "react";

import { codePointIndex, sameSpot } from "~/lib/text";
import { ClickHouse } from "./clickhouse";
import { Elasticsearch, OpenSearch } from "./elasticsearch";
import { Firebird } from "./firebird";
import { formatSql } from "./format";
import { mongodb, type MongoCatalog } from "./mongodb";
import { PartiQL } from "./partiql";
import { redis, redisDialect, type Keyspace } from "./redis";
import { sqlHighlighting } from "./theme";
import { Trino } from "./trino";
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
  /** format lays out the selection, or the whole document when nothing is selected, as one step to undo. It throws on text that cannot be read. */
  format(): void;
  setValue(value: string): void;
  reveal(at: number): void;
  focus(): void;
}

/** dialects are CodeMirror's, by the name an engine's traits give; another name is standard SQL. */
const dialects: Record<string, SQLDialect> = {
  PostgreSQL,
  MySQL,
  MariaSQL,
  SQLite,
  MSSQL,
  PLSQL,
  ClickHouse,
  Trino,
  PartiQL,
  Firebird,
  Elasticsearch,
  OpenSearch,
};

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
  const sqlDialect = dialects[dialect] ?? StandardSQL;
  return named(
    [
      sql({ dialect: sqlDialect, schema, upperCaseKeywords: true }),
      otherSchemas ? sqlDialect.language.data.of({ autocomplete: otherSchemas }) : [],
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
  /** catalog completes the MongoDB console's names, in place of schema. */
  catalog?: MongoCatalog;
  /** keyspace is what Redis's completion asks the connection for. */
  keyspace?: Keyspace;
  errorMark?: ErrorMark | null;
  autoFocus?: boolean;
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
  catalog,
  keyspace,
  errorMark,
  autoFocus,
}: SqlEditorProps) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const callbacks = useRef({ onChange, onRun, onFormat, onSave });
  callbacks.current = { onChange, onRun, onFormat, onSave };
  const language = useRef(new Compartment());

  useEffect(() => {
    const extensions: Extension[] = [
      ...common,
      highlightActiveLineGutter(),
      history(),
      indentOnInput(),
      closeBrackets(),
      autocompletion(),
      highlightActiveLine(),
      sqlHighlighting,
      language.current.of(languageOf(dialect, schema, otherSchemas, catalog, keyspace)),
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
        languageOf(dialect, schema, otherSchemas, catalog, keyspace),
      ),
    });
  }, [schema, otherSchemas, catalog, dialect, keyspace]);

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
    focus() {
      view.current?.focus();
    },
  }));

  return <div ref={host} className="sql-editor" />;
}
