import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import { faArrowRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateLeft";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faRotateLeft";
import { faSliders } from "@fortawesome/sharp-solid-svg-icons/faSliders";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { type ReactNode, useEffect, useState } from "react";
import { useBlocker, useLocation } from "react-router";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import type { Settings } from "~/gen/dbselect/v1/settings_pb";
import { errorMessage } from "~/lib/api";
import { own } from "~/lib/events";
import { saveSettings, useSettings } from "~/lib/settings";
import { countOf } from "~/lib/text";
import { refreshTools } from "~/lib/tools";
import { FieldRow, controlId } from "./field-row";
import {
  applied,
  blamed,
  differing,
  valuesOf,
  type Field,
  type Problems,
  type Values,
} from "./fields";
import { SectionHead, SettingsHead } from "./row";

/** Section is a part of a page of settings: a few that belong together, under one name. */
export interface Section {
  title: string;
  fields: Field[];
  /** fold keeps the section shut until it is opened, or holds a setting off its default: what is seldom worth changing. */
  fold?: boolean;
  /** id is the section's place in the page, which a link from elsewhere opens it at. */
  id?: string;
  /** summary says what a fold holds beside what is unsaved or off its default; note is drawn over its settings. */
  summary?: ReactNode;
  note?: ReactNode;
}

interface FormProps {
  title: string;
  lead: string;
  sections: Section[];
}

/**
 * focusSoon puts the keyboard in a control once it is drawn: one inside a fold is not until the fold has opened. A
 * keyboard put somewhere else meanwhile stays there, so a late frame never takes the control being typed in.
 */
function focusSoon(id: string, tries = 12, from = document.activeElement) {
  requestAnimationFrame(() => {
    if (document.activeElement !== from) {
      return;
    }
    const control = document.getElementById(id);
    control?.focus();
    if (tries > 0 && !control?.matches(":focus-within")) {
      focusSoon(id, tries - 1, from);
    }
  });
}

/**
 * SettingsForm is one page of settings: its sections of fields, each marked while it is unsaved or off its
 * default, and a bar that stays in reach with Save, what is unsaved, and the way back to the defaults.
 */
export function SettingsForm(props: FormProps) {
  const { data } = useSettings();
  if (!data?.settings || !data.defaults) {
    return <Busy>Reading the settings…</Busy>;
  }
  return (
    <Fields
      {...props}
      settings={data.settings}
      defaults={data.defaults}
      restart={data.restartRequired}
    />
  );
}

function Fields({
  title,
  lead,
  sections,
  settings,
  defaults,
  restart,
}: FormProps & { settings: Settings; defaults: Settings; restart: boolean }) {
  const fields = sections.flatMap((section) => section.fields);
  const saved = valuesOf(fields, settings);
  const standard = valuesOf(fields, defaults);
  // Only what is typed is held: a setting untouched shows what is saved, one listed late included.
  const [edits, setEdits] = useState<Values>({});
  const values = { ...saved, ...edits };
  const [problems, setProblems] = useState<Problems>({});
  const [flash, setFlash] = useState<{ round: number; keys: string[] }>({ round: 0, keys: [] });
  const [opened, setOpened] = useState<Record<string, boolean>>(() =>
    Object.fromEntries(
      sections.map((section) => [
        section.title,
        differing(section.fields, saved, standard).length > 0,
      ]),
    ),
  );

  const reveal = (key: string) => {
    const section = sections.find((s) => s.fields.some((f) => f.key === key));
    if (section?.fold) {
      setOpened((o) => ({ ...o, [section.title]: true }));
    }
    focusSoon(controlId(key));
  };
  const save = useMutation({
    mutationFn: ({ next }: { next: Settings; keys: string[] }) => saveSettings(next),
    onSuccess: (_, { keys }) => {
      setEdits({});
      setFlash((f) => ({ round: f.round + 1, keys }));
      notify("Settings saved");
      // A tool is looked for again under the path just saved for it.
      if (fields.some((field) => field.kind === "path" && keys.includes(field.key))) {
        void refreshTools();
      }
    },
    onError: (error) => {
      const field = blamed(fields, errorMessage(error));
      if (field) {
        reveal(field.key);
      }
    },
  });
  const refused = save.error ? blamed(fields, errorMessage(save.error)) : undefined;
  const problemOf = (key: string) =>
    problems[key] ?? (refused?.key === key ? errorMessage(save.error) : undefined);

  const unsaved = differing(fields, values, saved);
  const custom = differing(fields, values, standard);
  const wrong = fields.filter((field) => problemOf(field.key) !== undefined).length;

  const change = (key: string, value: string) => {
    setEdits((v) => ({ ...v, [key]: value }));
    setProblems(({ [key]: _, ...rest }) => rest);
    if (save.isError) {
      save.reset();
    }
  };
  const put = (next: Values) => {
    setEdits(next);
    setProblems({});
    save.reset();
  };
  const submit = () => {
    if (save.isPending) {
      return;
    }
    const result = applied(fields, values, settings);
    setProblems(result.problems ?? {});
    if (result.problems) {
      save.reset();
      reveal(fields.find((field) => field.key in result.problems)!.key);
    } else if (unsaved.length > 0) {
      save.mutate({ next: result.settings, keys: unsaved });
    }
  };

  const blocker = useBlocker(unsaved.length > 0);

  // A link to a section opens it and brings it to the top: as it is linked to, once its fold has opened, and
  // again when its settings are listed, which a section that asks the server for them does late.
  const { hash } = useLocation();
  const linked = sections.find((section) => section.id !== undefined && `#${section.id}` === hash);
  const linkedTitle = linked?.title;
  const linkedId = linked?.id;
  const listed = linked?.fields.length;
  const toLinked = () => {
    if (linkedId !== undefined) {
      document.getElementById(linkedId)?.scrollIntoView({ block: "start" });
    }
  };
  useEffect(() => {
    if (linkedTitle !== undefined) {
      setOpened((o) => (o[linkedTitle] ? o : { ...o, [linkedTitle]: true }));
      toLinked();
    }
  }, [linkedTitle, linkedId, listed]);

  const items: ToolbarItem[] = [
    {
      id: "save",
      label: "Save",
      icon: faFloppyDisk,
      place: "pinned",
      variant: "brand",
      appearance: "accent",
      disabled: unsaved.length === 0,
      loading: save.isPending,
      why: unsaved.length === 0 ? "Nothing here is unsaved" : undefined,
      onSelect: submit,
    },
    {
      id: "discard",
      label: "Discard",
      icon: faRotateLeft,
      disabled: unsaved.length === 0 || save.isPending,
      why: "Put back what is saved",
      onSelect: () => put({}),
    },
    {
      id: "reset",
      label: "Reset to defaults",
      icon: faArrowRotateLeft,
      place: "more",
      disabled: custom.length === 0 || save.isPending,
      why:
        custom.length === 0
          ? "every setting here is at its default"
          : `${countOf(custom.length, "setting")} put back, to be saved`,
      onSelect: () => put(standard),
    },
  ];
  useCommands((): Command[] => [
    ...(unsaved.length > 0
      ? [
          {
            id: "settings:save",
            group: "Settings",
            label: `Save ${title}`,
            detail: countOf(unsaved.length, "unsaved change"),
            icon: faFloppyDisk,
            run: submit,
          },
          {
            id: "settings:discard",
            group: "Settings",
            label: "Discard",
            icon: faRotateLeft,
            run: () => put({}),
          },
        ]
      : []),
    ...(custom.length > 0
      ? [
          {
            id: "settings:reset",
            group: "Settings",
            label: `Reset ${title} to defaults`,
            detail:
              custom.length === 1
                ? "1 setting off its default"
                : `${custom.length} settings off their defaults`,
            icon: faArrowRotateLeft,
            keywords: "defaults restore",
            run: () => put(standard),
          },
        ]
      : []),
  ]);

  const row = (field: Field) => (
    <FieldRow
      key={field.key}
      field={field}
      value={values[field.key] ?? ""}
      saved={saved[field.key]!}
      standard={standard[field.key]!}
      problem={problemOf(field.key)}
      restart={restart && field.startOnly === true}
      flash={flash.keys.includes(field.key) ? flash.round : 0}
      disabled={save.isPending}
      onChange={(value) => change(field.key, value)}
    />
  );

  return (
    <form
      className="settings-body"
      aria-label={title}
      noValidate
      onSubmit={(event) => {
        event.preventDefault();
        submit();
      }}
      onKeyDown={(event) => {
        if (event.key === "Enter" && (event.target as HTMLElement).localName === "wa-input") {
          event.preventDefault();
          submit();
        }
      }}
    >
      <SettingsHead title={title}>{lead}</SettingsHead>
      {sections.map((section) =>
        section.fold ? (
          <wa-details
            key={section.title}
            id={section.id}
            className="settings-fold"
            open={opened[section.title]}
            onwa-show={own(() => setOpened((o) => ({ ...o, [section.title]: true })))}
            onwa-after-show={own(() => section.id === linkedId && toLinked())}
            onwa-hide={own(() => setOpened((o) => ({ ...o, [section.title]: false })))}
          >
            <span slot="summary" className="settings-fold-summary">
              <FontAwesomeIcon icon={faSliders} />
              <span>{section.title}</span>
              <FoldChips
                unsaved={differing(section.fields, values, saved).length}
                custom={differing(section.fields, values, standard).length}
                wrong={section.fields.filter((f) => problemOf(f.key) !== undefined).length}
                summary={section.summary}
              />
            </span>
            {section.note}
            <div className="setting-list">{section.fields.map(row)}</div>
          </wa-details>
        ) : (
          <section key={section.title} id={section.id} className="settings-section">
            <SectionHead title={section.title} />
            {section.note}
            <div className="setting-list">{section.fields.map(row)}</div>
          </section>
        ),
      )}
      {save.error && !refused && (
        <ErrorCallout
          title="The settings were not saved"
          error={save.error}
          onRetry={submit}
          retrying={save.isPending}
        />
      )}
      <div className="settings-bar" data-busy={save.isPending}>
        <Toolbar
          label={`Save ${title}`}
          items={items}
          end={
            save.isPending ? (
              <Busy timed={false}>Saving…</Busy>
            ) : wrong > 0 ? (
              <span className="chip chip-danger">{countOf(wrong, "problem")}</span>
            ) : unsaved.length > 0 ? (
              <span key={unsaved.length} className="chip chip-highlight settings-bar-count">
                {unsaved.length} unsaved
              </span>
            ) : (
              <span>Everything is saved</span>
            )
          }
        />
      </div>
      <ConfirmDialog
        open={blocker.state === "blocked"}
        title="Leave without saving?"
        confirmLabel="Discard and leave"
        onConfirm={() => blocker.proceed?.()}
        onCancel={() => blocker.reset?.()}
      >
        <p>
          {countOf(unsaved.length, "change")} to {title} {unsaved.length === 1 ? "is" : "are"} not
          saved, and leaving this page drops {unsaved.length === 1 ? "it" : "them"}.
        </p>
      </ConfirmDialog>
    </form>
  );
}

/** FoldChips say what a shut fold holds, so nothing set inside it is out of sight. */
function FoldChips({
  unsaved,
  custom,
  wrong,
  summary,
}: {
  unsaved: number;
  custom: number;
  wrong: number;
  summary?: ReactNode;
}) {
  return (
    <span className="settings-fold-chips">
      {wrong > 0 && <span className="chip chip-danger">{countOf(wrong, "problem")}</span>}
      {unsaved > 0 && <span className="chip chip-highlight">{unsaved} unsaved</span>}
      {custom > 0 && <span className="chip">{custom} custom</span>}
      {summary ??
        (wrong + unsaved + custom === 0 && <span className="chip chip-quiet">all default</span>)}
    </span>
  );
}
