import { HighlightStyle, syntaxHighlighting, type TagStyle } from "@codemirror/language";
import { EditorView } from "@codemirror/view";
import { tags as t } from "@lezer/highlight";

const tokenStyles: TagStyle[] = [
  { tag: [t.keyword, t.operatorKeyword, t.modifier], class: "tok-keyword" },
  { tag: [t.string, t.special(t.string)], class: "tok-string" },
  { tag: [t.number, t.bool, t.null, t.atom], class: "tok-number" },
  { tag: [t.comment, t.lineComment, t.blockComment], class: "tok-comment" },
  { tag: [t.function(t.variableName), t.function(t.propertyName)], class: "tok-function" },
  { tag: [t.typeName, t.className], class: "tok-type" },
  { tag: [t.operator, t.punctuation], class: "tok-operator" },
  { tag: [t.variableName, t.propertyName, t.name], class: "tok-name" },
];

/** sqlHighlightStyle gives SQL the token classes, in the editor and wherever SQL is only read. */
export const sqlHighlightStyle = HighlightStyle.define(tokenStyles);
export const sqlHighlighting = syntaxHighlighting(sqlHighlightStyle);

/** jsonHighlighting gives a key a color of its own, apart from the strings that are values. */
export const jsonHighlighting = syntaxHighlighting(
  HighlightStyle.define([...tokenStyles, { tag: t.propertyName, class: "tok-property" }]),
);

const frame = "var(--db-frame)";
const rule = "var(--db-rule)";
const field = {
  boxSizing: "border-box",
  border: frame,
  borderRadius: "0",
  backgroundColor: "var(--wa-color-surface-default)",
  backgroundImage: "none",
  color: "var(--wa-color-text-normal)",
  lineHeight: "1.5",
};

export const theme = EditorView.theme({
  "&": {
    fontSize: "var(--wa-font-size-s)",
    backgroundColor: "var(--wa-color-surface-default)",
    color: "var(--wa-color-text-normal)",
  },
  "&.cm-focused": { outline: "none" },
  ".cm-scroller": {
    fontFamily: "var(--wa-font-family-code)",
    lineHeight: "1.6",
    scrollbarWidth: "thin",
  },
  ".cm-content": {
    caretColor: "var(--wa-color-text-normal)",
    padding: "var(--wa-space-xs) 0",
  },
  ".cm-line": { padding: "0 var(--wa-space-s)" },
  ".cm-placeholder": { color: "var(--wa-color-text-quiet)" },
  ".cm-cursor, .cm-dropCursor": {
    borderLeftColor: "var(--wa-color-text-normal)",
    borderLeftWidth: "var(--wa-border-width-s)",
  },
  ".cm-gutters": {
    backgroundColor: "var(--wa-color-surface-lowered)",
    color: "var(--wa-color-text-quiet)",
    borderRight: rule,
  },
  ".cm-lineNumbers .cm-gutterElement": {
    minWidth: "2ch",
    padding: "0 var(--wa-space-xs) 0 var(--wa-space-s)",
    fontSize: "var(--wa-font-size-xs)",
    lineHeight: "calc(var(--wa-font-size-s) * 1.6)",
  },
  ".cm-foldGutter .cm-gutterElement": { padding: "0 var(--wa-space-3xs)", cursor: "pointer" },
  ".cm-activeLine": { backgroundColor: "var(--editor-active-line)" },
  ".cm-activeLineGutter": {
    backgroundColor: "transparent",
    color: "var(--wa-color-text-normal)",
    fontWeight: "var(--wa-font-weight-bold)",
  },
  ".cm-selectionBackground": { backgroundColor: "var(--wa-color-neutral-fill-normal)" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground": {
    backgroundColor: "var(--wa-color-brand-fill-normal)",
  },
  ".cm-matchingBracket, &.cm-focused .cm-matchingBracket": {
    backgroundColor: "transparent",
    outline: "var(--db-rule-width) solid var(--wa-color-brand-border-loud)",
  },
  ".cm-nonmatchingBracket, &.cm-focused .cm-nonmatchingBracket": {
    backgroundColor: "transparent",
    outline: "var(--db-rule-width) solid var(--wa-color-danger-border-loud)",
  },
  ".cm-selectionMatch": { backgroundColor: "var(--editor-match)" },
  ".cm-searchMatch": {
    backgroundColor: "var(--editor-match)",
    outline: "var(--db-rule-width) solid var(--wa-color-warning-border-loud)",
  },
  ".cm-searchMatch.cm-searchMatch-selected": {
    backgroundColor: "var(--editor-match-current)",
    outline: "var(--wa-border-width-s) solid var(--editor-match-ring)",
  },
  ".cm-error-mark": {
    textDecoration: "underline wavy var(--wa-color-danger-fill-loud)",
    textDecorationSkipInk: "none",
    textUnderlineOffset: "0.25em",
  },
  ".cm-no-where": {
    textDecoration: "underline wavy var(--wa-color-warning-border-loud)",
    textDecorationSkipInk: "none",
    textUnderlineOffset: "0.25em",
  },
  ".cm-no-where-says": {
    maxWidth: "min(28rem, 92vw)",
    padding: "var(--wa-space-2xs) var(--wa-space-s)",
    fontFamily: "var(--wa-font-family-body)",
    fontSize: "var(--wa-font-size-xs)",
  },
  ".cm-snippetField": {
    outline: "var(--db-rule-width) solid var(--wa-color-brand-border-loud)",
    backgroundColor: "transparent",
  },
  ".cm-snippetFieldPosition": {
    borderLeft: "var(--db-rule-width) solid var(--wa-color-brand-border-loud)",
  },
  ".cm-error-line": { backgroundColor: "var(--editor-error-line)" },
  ".cm-foldPlaceholder": {
    margin: "0 var(--wa-space-3xs)",
    padding: "0 var(--wa-space-2xs)",
    border: rule,
    borderRadius: "0",
    backgroundColor: "var(--wa-color-surface-lowered)",
    color: "var(--wa-color-text-quiet)",
  },
  ".cm-tooltip": {
    border: frame,
    borderRadius: "0",
    backgroundColor: "var(--wa-color-surface-raised)",
    color: "var(--wa-color-text-normal)",
    boxShadow: "var(--wa-shadow-s)",
  },
  ".cm-tooltip.cm-tooltip-autocomplete > ul": {
    minWidth: "min(16rem, 70vw)",
    maxWidth: "min(36rem, 92vw)",
    maxHeight: "15rem",
    fontFamily: "var(--wa-font-family-code)",
    fontSize: "var(--db-font-size-data)",
    scrollbarWidth: "thin",
  },
  ".cm-tooltip.cm-tooltip-autocomplete > ul > li": {
    display: "flex",
    alignItems: "baseline",
    padding: "var(--wa-space-3xs) var(--wa-space-s)",
    lineHeight: "1.6",
  },
  ".cm-tooltip.cm-tooltip-autocomplete > ul > li[aria-selected]": {
    backgroundColor: "var(--db-color-block)",
    color: "var(--db-color-on-block)",
  },
  ".cm-completionLabel": {
    flex: "0 1 auto",
    minWidth: "0",
    overflow: "hidden",
    textOverflow: "ellipsis",
    whiteSpace: "nowrap",
  },
  ".cm-completionMatchedText": {
    textDecoration: "none",
    fontWeight: "var(--wa-font-weight-bold)",
    color: "var(--wa-color-brand-on-quiet)",
  },
  "li[aria-selected] .cm-completionMatchedText": {
    color: "inherit",
    textDecoration: "underline",
  },
  ".cm-completionDetail": {
    marginInlineStart: "auto",
    paddingInlineStart: "var(--wa-space-l)",
    flex: "0 1 auto",
    minWidth: "min(9rem, 40%)",
    overflow: "hidden",
    color: "var(--wa-color-text-quiet)",
    fontFamily: "var(--wa-font-family-body)",
    fontSize: "var(--wa-font-size-xs)",
    fontStyle: "normal",
    textOverflow: "ellipsis",
    whiteSpace: "nowrap",
  },
  "li[aria-selected] .cm-completionDetail": { color: "inherit", opacity: "0.8" },
  ".cm-tooltip.cm-completionInfo": {
    padding: "var(--wa-space-xs) var(--wa-space-s)",
    fontFamily: "var(--wa-font-family-body)",
    fontSize: "var(--wa-font-size-xs)",
  },
  ".cm-helper-sql": {
    margin: "0",
    padding: "0",
    border: "0",
    backgroundColor: "transparent",
    maxHeight: "12rem",
    overflow: "auto",
    fontFamily: "var(--wa-font-family-code)",
    fontSize: "var(--db-font-size-data)",
    lineHeight: "1.6",
    whiteSpace: "pre-wrap",
    overflowWrap: "anywhere",
    scrollbarWidth: "thin",
  },
  ".cm-helper-sql + p": {
    margin: "var(--wa-space-2xs) 0 0",
    color: "var(--wa-color-text-quiet)",
    overflowWrap: "anywhere",
  },
  ".cm-panels": {
    backgroundColor: "var(--wa-color-surface-lowered)",
    color: "var(--wa-color-text-normal)",
    fontFamily: "var(--wa-font-family-body)",
    fontSize: "var(--wa-font-size-xs)",
  },
  ".cm-panels.cm-panels-top": { borderBottom: rule },
  ".cm-panels.cm-panels-bottom": { borderTop: rule },
  ".cm-panel.cm-search": {
    display: "flex",
    flexWrap: "wrap",
    alignItems: "center",
    gap: "var(--wa-space-2xs) var(--wa-space-xs)",
    padding: "var(--wa-space-xs) var(--wa-space-2xl) var(--wa-space-xs) var(--wa-space-s)",
    isolation: "isolate",
    animation: "db-fade var(--wa-transition-normal) linear backwards",
  },
  ".cm-panel.cm-search br": { flex: "1 0 100%", height: "0", content: '""' },
  ".cm-panel.cm-search label": {
    display: "inline-flex",
    alignItems: "center",
    gap: "var(--wa-space-3xs)",
    fontSize: "inherit",
    whiteSpace: "nowrap",
    cursor: "pointer",
  },
  ".cm-panel.cm-search input[type=checkbox]": {
    margin: "0",
    accentColor: "var(--wa-color-brand-fill-loud)",
  },
  ".cm-textfield": {
    ...field,
    flex: "1 1 9rem",
    minWidth: "0",
    maxWidth: "20rem",
    margin: "0",
    padding: "var(--wa-space-3xs) var(--wa-space-xs)",
    fontFamily: "var(--wa-font-family-code)",
    fontSize: "var(--db-font-size-data)",
  },
  ".cm-textfield:focus-visible": {
    outline: "var(--wa-focus-ring)",
    outlineOffset: "var(--wa-focus-ring-offset)",
  },
  ".cm-button": {
    ...field,
    margin: "0",
    padding: "var(--wa-space-3xs) var(--wa-space-s)",
    fontFamily: "inherit",
    fontSize: "inherit",
    fontWeight: "var(--wa-font-weight-semibold)",
    cursor: "pointer",
  },
  ".cm-button:hover": { backgroundColor: "var(--wa-color-neutral-fill-quiet)" },
  ".cm-button:active": {
    backgroundColor: "var(--db-color-block)",
    backgroundImage: "none",
    color: "var(--db-color-on-block)",
  },
  ".cm-panel.cm-search [name=close]": {
    position: "absolute",
    top: "var(--wa-space-2xs)",
    right: "var(--wa-space-2xs)",
    width: "1.75rem",
    height: "1.75rem",
    padding: "0",
    border: "0",
    background: "transparent",
    color: "var(--wa-color-text-quiet)",
    fontSize: "var(--wa-font-size-l)",
    lineHeight: "1",
    cursor: "pointer",
  },
  ".cm-panel.cm-search [name=close]:hover": { color: "var(--wa-color-text-normal)" },
});
