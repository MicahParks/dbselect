import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/drawer/drawer.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { create } from "@bufbuild/protobuf";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { SqlEditor } from "~/editor/sql-editor";
import { type Snippet, SnippetSchema } from "~/gen/dbselect/v1/snippet_pb";
import { snippetClient } from "~/lib/api";
import { engineName } from "~/lib/engine";
import { own, typed } from "~/lib/events";
import { refreshSnippets, snippetsQuery } from "~/lib/snippets";
import {
  lettersNote,
  sameDraft,
  type SnippetDraft,
  snippetProblems,
  sqlEngines,
} from "./snippet-draft";

/** Form is what the drawer holds while it is open: the snippet it edits, as it was and as it is typed. */
interface Form {
  /** id is the saved snippet edited, or empty for a new one. */
  id: string;
  start: SnippetDraft;
  draft: SnippetDraft;
  /** touched are the fields whose problems are shown. */
  touched: { letters: boolean; sql: boolean };
}

/**
 * SnippetDrawer writes a snippet of the customer's, or edits one. A snippet without an id is one to start from, as a
 * copy of a built-in is, and sql is the query a new one starts with.
 */
export function SnippetDrawer({
  open,
  snippet,
  sql = "",
  onClose,
  onSaved,
}: {
  open: boolean;
  snippet?: Snippet;
  sql?: string;
  onClose: () => void;
  onSaved?: (snippet: Snippet) => void;
}) {
  const [form, setForm] = useState<Form>();
  const [asking, setAsking] = useState(false);
  const letters = useRef<WaInput>(null);
  const { data } = useQuery({ ...snippetsQuery, enabled: open });
  const save = useMutation({
    mutationFn: async ({ id, draft }: Form) => {
      const written = create(SnippetSchema, {
        id,
        letters: draft.letters.trim(),
        name: draft.name.trim(),
        sql: draft.sql,
        engines: draft.engines,
      });
      const response = await (id === ""
        ? snippetClient.createSnippet({ snippet: written })
        : snippetClient.updateSnippet({ snippet: written }));
      await refreshSnippets();
      return response.snippet ?? written;
    },
    onSuccess: (saved) => {
      notify(`Saved the snippet ${saved.letters}`);
      onSaved?.(saved);
      onClose();
    },
  });
  useEffect(() => {
    if (open) {
      const start: SnippetDraft = {
        letters: snippet?.letters ?? "",
        name: snippet?.name ?? "",
        sql: snippet?.sql ?? sql,
        engines: snippet?.engines ?? [],
      };
      setForm({
        id: snippet?.id ?? "",
        start,
        draft: start,
        touched: { letters: false, sql: false },
      });
      save.reset();
    }
  }, [open]);

  const problems = form ? snippetProblems(form.draft, data?.snippets ?? [], form.id) : {};
  const blocked = problems.letters !== undefined || problems.sql !== undefined;
  // What is wrong is said once: under its field when that was typed in, else beside Save.
  const why =
    (!form?.touched.letters && problems.letters) || (!form?.touched.sql && problems.sql) || "";
  const set = (patch: Partial<SnippetDraft>, touched?: Partial<Form["touched"]>) =>
    setForm(
      (f) => f && { ...f, draft: { ...f.draft, ...patch }, touched: { ...f.touched, ...touched } },
    );
  const submit = () => {
    if (!form || save.isPending) {
      return;
    }
    setForm({ ...form, touched: { letters: true, sql: true } });
    if (!blocked) {
      save.mutate(form);
    } else if (problems.letters) {
      letters.current?.focus();
    }
  };
  // Every way out asks first where something was typed: Cancel, Escape, the X, and a click outside.
  const leave = () => {
    if (save.isPending) {
      return false;
    }
    if (form && !sameDraft(form.draft, form.start)) {
      setAsking(true);
      return false;
    }
    return true;
  };

  return (
    <>
      <wa-drawer
        label={form && form.id !== "" ? `Edit ${form.start.letters}` : "New snippet"}
        placement="end"
        open={open}
        className="snippet-drawer"
        onwa-hide={own((event) => {
          // `open` is still true only for a close the customer asked for, not for the caller's own.
          if (open && !leave()) {
            event.preventDefault();
          }
        })}
        onwa-after-show={own(() => letters.current?.focus())}
        onwa-after-hide={own(() => {
          setForm(undefined);
          onClose();
        })}
      >
        {form && (
          <>
            <form
              className="stage-form snippet-form"
              aria-label="Snippet"
              noValidate
              inert={save.isPending}
              onSubmit={(event) => {
                event.preventDefault();
                submit();
              }}
              onKeyDown={(event) => {
                if (
                  event.key === "Enter" &&
                  (event.target as HTMLElement).localName === "wa-input"
                ) {
                  event.preventDefault();
                  submit();
                }
              }}
            >
              <div className="field">
                <wa-input
                  ref={(e: WaInput | null) => void (letters.current = e)}
                  label="Letters"
                  className="mono-value"
                  hint={
                    problems.letters === undefined && lettersNote(form.draft.letters) !== ""
                      ? lettersNote(form.draft.letters)
                      : "What you type: letters, digits, and _."
                  }
                  maxlength={32}
                  autocomplete="off"
                  autocapitalize="off"
                  spellcheck={false}
                  value={form.draft.letters}
                  onInput={(e) => set({ letters: typed(e) }, { letters: true })}
                ></wa-input>
                {form.touched.letters && problems.letters && (
                  <p className="field-error">{problems.letters}</p>
                )}
              </div>
              <wa-input
                label="Name"
                hint="Shown beside the letters in the list."
                autocomplete="off"
                value={form.draft.name}
                onInput={(e) => set({ name: typed(e) })}
              ></wa-input>
              <div className="field snippet-query" role="group" aria-label="Query">
                <span className="field-label">Query</span>
                <div className="sql-drawer-editor">
                  <SqlEditor
                    dialect=""
                    formatDialect=""
                    value={form.start.sql}
                    onChange={(text) => set({ sql: text }, { sql: true })}
                    onRun={submit}
                    onSave={submit}
                    onFormat={() =>
                      notify("Format does not read a snippet: its places are no SQL.", "warning")
                    }
                  />
                </div>
                {form.touched.sql && problems.sql && <p className="field-error">{problems.sql}</p>}
                <p className="stage-note">
                  Write <code>{"${name}"}</code> for a place to fill in. <code>{"${}"}</code> is
                  where the cursor ends.
                </p>
              </div>
              <wa-select
                label="Only on"
                placeholder="Every SQL database"
                multiple
                with-clear
                max-options-visible={2}
                value={form.draft.engines.map(String)}
                onInput={(e) =>
                  set({ engines: [(e.target as WaSelect).value ?? []].flat().map(Number) })
                }
              >
                {sqlEngines.map((engine) => (
                  <wa-option key={engine} value={String(engine)}>
                    {engineName(engine)}
                  </wa-option>
                ))}
              </wa-select>
              {save.error && <ErrorCallout title="The snippet was not saved" error={save.error} />}
            </form>
            {why !== "" && (
              <span slot="footer" className="stage-note snippet-why">
                {why}
              </span>
            )}
            <wa-button
              slot="footer"
              appearance="plain"
              disabled={save.isPending}
              onClick={() => leave() && onClose()}
            >
              Cancel
            </wa-button>
            <wa-button
              slot="footer"
              variant="brand"
              disabled={blocked}
              loading={save.isPending}
              onClick={submit}
            >
              Save snippet
            </wa-button>
          </>
        )}
      </wa-drawer>
      <ConfirmDialog
        open={asking}
        title="Discard this snippet's edits?"
        confirmLabel="Discard"
        onConfirm={() => {
          setAsking(false);
          onClose();
        }}
        onCancel={() => setAsking(false)}
      >
        <p>What you typed is not saved.</p>
      </ConfirmDialog>
    </>
  );
}
