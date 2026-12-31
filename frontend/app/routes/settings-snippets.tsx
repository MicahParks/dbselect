import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaButton from "@awesome.me/webawesome-pro/dist/components/button/button.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { clone, create } from "@bufbuild/protobuf";
import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { type ReactNode, useRef, useState } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { plainSnippets } from "~/editor/built-in-snippets";
import { SettingsSchema } from "~/gen/dbselect/v1/settings_pb";
import { type Snippet, SnippetSchema } from "~/gen/dbselect/v1/snippet_pb";
import { snippetClient } from "~/lib/api";
import { fetchSettings, saveSettings, useSettings } from "~/lib/settings";
import { refreshSnippets, snippetsQuery } from "~/lib/snippets";
import { SectionHead, SettingRow, SettingsHead } from "~/settings/row";
import { enginesText, firstLine } from "~/settings/snippet-draft";
import { SnippetDrawer } from "~/settings/snippet-drawer";

/** SettingsSnippets is the customer's own snippets of the SQL editor, and the ones dbSelect comes with. */
export default function SettingsSnippets() {
  const { data, error, isFetching, refetch } = useQuery(snippetsQuery);
  const settings = useSettings().data?.settings;
  const [editing, setEditing] = useState<{ open: boolean; snippet?: Snippet }>({ open: false });
  const [deleting, setDeleting] = useState<Snippet>();
  // The row last saved is marked for a moment; round starts the mark again on a second save.
  const [flash, setFlash] = useState({ round: 0, row: "" });
  // A new key puts a switch back where it was when its save failed.
  const [failures, setFailures] = useState(0);
  const start = useRef<WaButton>(null);
  const flashed = (row: string) => (flash.row === row ? flash.round : 0);
  const mark = (row: string) => setFlash((f) => ({ round: f.round + 1, row }));

  const remove = useMutation({
    mutationFn: async (snippet: Snippet) => {
      await snippetClient.deleteSnippet({ id: snippet.id });
      await refreshSnippets();
    },
    onSuccess: (_, snippet) => {
      setDeleting(undefined);
      notify(`Deleted the snippet ${snippet.letters}`);
      // The button that asked went with its row.
      requestAnimationFrame(() => start.current?.focus());
    },
  });
  const turn = useMutation({
    mutationFn: async ({ letters, on }: { letters: string; on: boolean }) => {
      const now = (await fetchSettings()).settings;
      if (!now) {
        return;
      }
      const next = clone(SettingsSchema, now);
      next.snippetsOff = next.snippetsOff.filter((l) => l.toLowerCase() !== letters);
      if (!on) {
        next.snippetsOff.push(letters);
      }
      await saveSettings(next);
    },
    onSuccess: (_, { letters }) => mark(`built-in ${letters}`),
    onError: () => setFailures((n) => n + 1),
  });

  useCommands((): Command[] => [
    {
      id: "settings:new-snippet",
      group: "Settings",
      label: "New snippet",
      icon: faPlus,
      run: () => setEditing({ open: true }),
    },
  ]);

  const own = data?.snippets ?? [];
  const off = (settings?.snippetsOff ?? []).map((l) => l.toLowerCase());

  return (
    <div className="settings-body">
      <SettingsHead
        title="Snippets"
        status={
          <wa-button
            ref={(e: WaButton | null) => void (start.current = e)}
            variant="brand"
            className="cta"
            onClick={() => setEditing({ open: true })}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faPlus} />
            </span>
            New snippet
          </wa-button>
        }
      >
        Type a snippet's letters in the SQL editor and press <kbd>Tab</kbd>. Write{" "}
        <code>{"${name}"}</code> where something is to be filled in; the same name twice is typed
        once.{" "}
        <a href="/docs/sql-editor#snippets" target="_blank" rel="noreferrer">
          Snippets in the docs
        </a>
      </SettingsHead>

      <section className="settings-section" aria-labelledby="own-snippets">
        <SectionHead id="own-snippets" title="Yours" />
        {error ? (
          <ErrorCallout
            title="Your snippets could not be read"
            error={error}
            onRetry={() => void refetch()}
            retrying={isFetching}
          />
        ) : !data ? (
          <Busy>Reading your snippets…</Busy>
        ) : own.length === 0 ? (
          <p className="stage-note snippet-none">
            You have written none. Start one, or copy a built-in and change it.
          </p>
        ) : (
          <div className="setting-list">
            {own.map((snippet) => (
              <Row
                key={snippet.id}
                letters={snippet.letters}
                name={snippet.name}
                sql={snippet.sql}
                flash={flashed(snippet.id)}
                marks={
                  snippet.engines.length > 0 && (
                    <span className="chip chip-quiet">{enginesText(snippet.engines)} only</span>
                  )
                }
              >
                <wa-button
                  size="s"
                  appearance="plain"
                  onClick={() => setEditing({ open: true, snippet })}
                >
                  <span slot="start">
                    <FontAwesomeIcon icon={faPen} />
                  </span>
                  Edit<span className="wa-visually-hidden"> {snippet.letters}</span>
                </wa-button>
                <wa-button
                  size="s"
                  appearance="plain"
                  variant="danger"
                  onClick={() => {
                    remove.reset();
                    setDeleting(snippet);
                  }}
                >
                  <span slot="start">
                    <FontAwesomeIcon icon={faTrash} />
                  </span>
                  Delete<span className="wa-visually-hidden"> {snippet.letters}</span>
                </wa-button>
              </Row>
            ))}
          </div>
        )}
      </section>

      <section className="settings-section" aria-labelledby="built-in-snippets">
        <SectionHead id="built-in-snippets" title="Built in" />
        {turn.error && <ErrorCallout title="The switch was not saved" error={turn.error} />}
        <div className="setting-list">
          {plainSnippets.map((snippet) => {
            const { letters, name, sql } = snippet;
            const twin = own.find((s) => s.letters.toLowerCase() === letters);
            // One of the customer's that is kept to some databases takes the built-in's place on those alone.
            const replaced = twin !== undefined && twin.engines.length === 0;
            return (
              <Row
                key={letters}
                letters={letters}
                name={name}
                sql={sql}
                flash={flashed(`built-in ${letters}`)}
                marks={
                  twin && (
                    <span className="chip chip-quiet">
                      replaced by yours{!replaced && ` on ${enginesText(twin.engines)}`}
                    </span>
                  )
                }
              >
                <wa-button
                  size="s"
                  appearance="plain"
                  disabled={twin !== undefined}
                  onClick={() =>
                    setEditing({
                      open: true,
                      snippet: create(SnippetSchema, { letters, name, sql }),
                    })
                  }
                >
                  <span slot="start">
                    <FontAwesomeIcon icon={faCopy} />
                  </span>
                  Copy<span className="wa-visually-hidden"> {letters}</span> to yours
                </wa-button>
                <wa-switch
                  key={failures}
                  checked={!replaced && !off.includes(letters)}
                  disabled={replaced || !settings || turn.isPending}
                  onInput={(e) => turn.mutate({ letters, on: (e.target as WaSwitch).checked })}
                >
                  On<span className="wa-visually-hidden"> for {letters}</span>
                </wa-switch>
              </Row>
            );
          })}
        </div>
      </section>

      <SnippetDrawer
        open={editing.open}
        snippet={editing.snippet}
        onClose={() => setEditing((e) => ({ ...e, open: false }))}
        onSaved={(snippet) => mark(snippet.id)}
      />
      <ConfirmDialog
        open={deleting !== undefined}
        title={`Delete the snippet ${deleting?.letters ?? ""}?`}
        confirmLabel="Delete snippet"
        busy={remove.isPending}
        onConfirm={() => deleting && remove.mutate(deleting)}
        onCancel={() => setDeleting(undefined)}
      >
        <p>It is removed from dbSelect's config file.</p>
        {remove.error && <ErrorCallout title="It was not deleted" error={remove.error} />}
      </ConfirmDialog>
    </div>
  );
}

function Row({
  letters,
  name,
  sql,
  marks,
  flash,
  children,
}: {
  letters: string;
  name: string;
  sql: string;
  marks: ReactNode;
  flash: number;
  children: ReactNode;
}) {
  return (
    <SettingRow
      control="actions"
      name={
        <>
          <span className="chip chip-name">{letters}</span> {name}
        </>
      }
      hint={<span className="snippet-line mono">{firstLine(sql)}</span>}
      marks={marks}
      flash={flash}
    >
      {children}
    </SettingRow>
  );
}
