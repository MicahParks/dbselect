import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/drawer/drawer.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faListOl } from "@fortawesome/sharp-solid-svg-icons/faListOl";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { type ReactNode, useEffect, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar } from "~/components/toolbar";
import type { SequenceDetails } from "~/gen/dbselect/v1/catalog_pb";
import { client, unchangedTitle } from "~/lib/api";
import { autofocus } from "~/lib/autofocus";
import { own, typed } from "~/lib/events";
import { invalidateCatalog, sequenceQuery } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";
import { ChangesBar } from "./changes-bar";
import { ReadFailure } from "./read-failure";
import { SqlText } from "./sql-text";
import { StageForm } from "./stage-form";
import { tableId, useChanges } from "./store";
import type { SequenceEdit } from "./structure";
import { yesNo } from "./structure-listings";

/** settingsOf is what a sequence's drawer edits, as the sequence has it now. */
function settingsOf(s: SequenceDetails): Required<SequenceEdit> {
  return {
    increment: s.increment,
    minValue: s.minValue,
    maxValue: s.maxValue,
    cache: s.cache,
    cycle: s.cycle,
    restartWith: "",
  };
}

/** Head is the first row of a sequence's tab: what it is, and what the tab puts beside its name. */
function Head({ schema, name, children }: { schema: string; name: string; children?: ReactNode }) {
  return (
    <header className="pane-head">
      <FontAwesomeIcon icon={faListOl} className="text-quiet" fixedWidth />
      <h1 className="pane-title mono" title={`${schema}.${name}`}>
        <span className="truncate">
          <span className="text-quiet">{schema}.</span>
          {name}
        </span>
      </h1>
      <span className="chip">sequence</span>
      {children}
    </header>
  );
}

/**
 * SequencePanel is a sequence's tab: its settings, the values it has handed out, its definition, and its pending
 * edit, applied by its bar as a table's structure is.
 */
export function SequencePanel({ schema, name }: { schema: string; name: string }) {
  const { connection, structure } = useWorkspace();
  const sequence = useQuery(sequenceQuery(connection.id, schema, name));
  const changes = useChanges(structure, tableId(schema, name));
  const [editing, setEditing] = useState(false);
  const s = sequence.data?.sequence;
  const readOnly = connection.readOnly ? "This session is read-only." : "";

  useCommands((): Command[] =>
    s && readOnly === ""
      ? [
          {
            id: `sequence:${schema}.${name}:edit`,
            group: "This sequence",
            label: "Edit sequence",
            detail: `${schema}.${name}`,
            icon: faPen,
            keywords: "increment minimum maximum cache cycle restart alter",
            run: () => setEditing(true),
          },
        ]
      : [],
  );

  if (sequence.isPending) {
    return (
      <div className="tab-pane" data-busy="true" aria-busy="true">
        <Head schema={schema} name={name}>
          <Busy>Reading the sequence…</Busy>
        </Head>
        <div className="pane-scroll structure-scroll" aria-hidden="true">
          <wa-skeleton effect="sheen" style={{ width: "8rem" }}></wa-skeleton>
          <wa-skeleton effect="sheen" style={{ height: "4rem" }}></wa-skeleton>
          <wa-skeleton effect="sheen" style={{ width: "8rem" }}></wa-skeleton>
          <wa-skeleton effect="sheen" style={{ height: "7rem" }}></wa-skeleton>
        </div>
      </div>
    );
  }
  if (sequence.error || !s) {
    return (
      <div className="tab-pane">
        <Head schema={schema} name={name} />
        <ReadFailure
          title={`${schema}.${name} could not be read`}
          query={sequence}
          gone="The database has no sequence of this name now."
        />
      </div>
    );
  }
  const edit = changes.sequence ?? {};
  const fact = (label: string, value: string, pending?: string) => (
    <div className="fact-tile">
      <dt className="eyebrow">{label}</dt>
      <dd className="mono">
        {pending === undefined ? (
          value || <span className="text-quiet">none</span>
        ) : (
          <>
            {value !== "" && <span className="fact-was">{value}</span>}{" "}
            <span className="pending-value">
              {value !== "" && <span className="wa-visually-hidden">becomes </span>}
              {pending || "none"}
            </span>
          </>
        )}
      </dd>
    </div>
  );

  return (
    <div className="tab-pane">
      <Head schema={schema} name={name}>
        {s.ownedBy !== "" && (
          <div className="pane-facts">
            <span>
              owned by <span className="mono">{s.ownedBy}</span>
            </span>
          </div>
        )}
      </Head>
      <div className="structure-tab">
        <Toolbar
          label="Sequence"
          items={[
            {
              id: "edit",
              label: "Edit sequence",
              icon: faPen,
              place: "pinned",
              appearance: "outlined",
              disabled: readOnly !== "",
              why: readOnly,
              onSelect: () => setEditing(true),
            },
          ]}
        />
        <div className="pane-scroll structure-scroll">
          <section className="structure-section">
            <div className="section-head">
              <h2 className="eyebrow">Settings</h2>
            </div>
            <dl className="fact-tiles">
              {fact("Type", s.dataType)}
              {s.startValue !== "" && fact("Start", s.startValue)}
              {fact("Increment", s.increment, edit.increment)}
              {fact("Minimum", s.minValue, edit.minValue)}
              {fact("Maximum", s.maxValue, edit.maxValue)}
              {fact("Cache", s.cache, edit.cache)}
              {fact(
                "Cycles",
                yesNo(s.cycle),
                edit.cycle === undefined ? undefined : yesNo(edit.cycle),
              )}
              {s.nextUncached !== ""
                ? fact("Next not cached", s.nextUncached)
                : fact("Last value", s.lastValue)}
              {edit.restartWith !== undefined && fact("Next value", "", edit.restartWith)}
              {s.ownedBy !== "" && fact("Owned by", s.ownedBy)}
            </dl>
          </section>
          <section className="structure-section">
            <div className="section-head">
              <h2 className="eyebrow">Definition</h2>
              <div className="section-head-actions">
                <wa-copy-button value={s.definition} copy-label="Copy"></wa-copy-button>
              </div>
            </div>
            <SqlText text={s.definition} />
          </section>
        </div>
        <SequenceBar schema={schema} name={name} edit={changes.sequence} />
      </div>
      <SequenceDrawer
        open={editing}
        name={`${schema}.${name}`}
        settings={settingsOf(s)}
        edit={edit}
        onSave={(now) => structure.editSequence(tableId(schema, name), settingsOf(s), now)}
        onClose={() => setEditing(false)}
      />
    </div>
  );
}

const whole = /^-?\d+$/;

/** SequenceDrawer edits a sequence's settings and the value it hands out next, as a pending change. */
function SequenceDrawer({
  open,
  name,
  settings,
  edit,
  onSave,
  onClose,
}: {
  open: boolean;
  name: string;
  settings: Required<SequenceEdit>;
  edit: SequenceEdit;
  onSave: (now: Required<SequenceEdit>) => void;
  onClose: () => void;
}) {
  const [values, setValues] = useState(settings);
  const [tried, setTried] = useState(false);
  useEffect(() => {
    if (open) {
      setValues({ ...settings, ...edit });
      setTried(false);
    }
  }, [open]);
  const set = (patch: Partial<SequenceEdit>) => setValues((v) => ({ ...v, ...patch }));
  const errors: Partial<Record<keyof SequenceEdit, string>> = {
    increment: !whole.test(values.increment)
      ? "A whole number, as 1 or -1."
      : /^-?0+$/.test(values.increment)
        ? "A sequence cannot count by zero."
        : "",
    minValue: values.minValue === "" || whole.test(values.minValue) ? "" : "A whole number.",
    maxValue: values.maxValue === "" || whole.test(values.maxValue) ? "" : "A whole number.",
    cache: values.cache === "" || /^\d+$/.test(values.cache) ? "" : "A whole number, 1 or more.",
    restartWith:
      values.restartWith === "" || whole.test(values.restartWith) ? "" : "A whole number.",
  };
  const ready = Object.values(errors).every((error) => error === "");
  const number = (label: string, key: keyof SequenceEdit, hint: string) => (
    <div className="field">
      <wa-input
        ref={key === "increment" ? autofocus : undefined}
        label={label}
        className="mono-value"
        inputmode="numeric"
        hint={hint}
        value={String(values[key])}
        onInput={(e) => set({ [key]: typed(e).trim() })}
      ></wa-input>
      {tried && errors[key] && <p className="field-error">{errors[key]}</p>}
    </div>
  );
  return (
    <wa-drawer
      label={`Sequence ${name}`}
      placement="end"
      open={open}
      onwa-after-hide={own(onClose)}
    >
      <StageForm
        label="Save sequence"
        onClose={onClose}
        onSubmit={() => {
          setTried(true);
          if (ready) {
            onSave(values);
            onClose();
          }
        }}
      >
        {number(
          "Increment",
          "increment",
          "A whole number other than zero; below zero counts down.",
        )}
        {number("Minimum", "minValue", "Empty is the database's default.")}
        {number("Maximum", "maxValue", "Empty is the database's default.")}
        {number(
          "Cache",
          "cache",
          "How many values the database reserves ahead. Empty or 1 is none.",
        )}
        <wa-switch
          checked={values.cycle}
          onInput={(e) => set({ cycle: (e.target as WaSwitch).checked })}
        >
          Cycles: starts again past its end
        </wa-switch>
        {number("Restart with", "restartWith", "The value it hands out next. Empty leaves it.")}
        <p className="stage-note">
          Nothing runs yet: the change waits under the sequence until Apply.
        </p>
      </StageForm>
    </wa-drawer>
  );
}

/** SequenceBar is a sequence's pending edit: its statement, Discard, and Apply. */
function SequenceBar({
  schema,
  name,
  edit,
}: {
  schema: string;
  name: string;
  edit: SequenceEdit | null;
}) {
  const { connection, structure } = useWorkspace();
  const id = tableId(schema, name);
  const target = { connectionId: connection.id, schema, name };
  const apply = useMutation({
    mutationFn: async () => {
      const sent = edit ?? {};
      await client.alterSequence({ ...target, change: sent });
      structure.sequenceApplied(id, sent);
    },
    onSuccess: async () => {
      notify(`Changed ${schema}.${name}`);
      await invalidateCatalog(connection.id);
    },
  });
  const reset = apply.reset;
  useEffect(() => {
    if (!apply.isPending) {
      reset();
    }
  }, [edit, reset]);
  if (edit === null) {
    return null;
  }
  return (
    <ChangesBar
      name="Pending sequence changes"
      count={1}
      parts="its settings"
      lost={
        <>
          The changes to{" "}
          <span className="mono">
            {schema}.{name}
          </span>{" "}
          that are not applied will be lost. The database is not changed.
        </>
      }
      plan={{
        key: [target, edit],
        statements: async (signal) =>
          (await client.alterSequence({ ...target, change: edit, validateOnly: true }, { signal }))
            .statements,
      }}
      action={{
        label: "Apply",
        hint: "Apply in one statement (Ctrl+S)",
        busy: apply.isPending,
        run: () => apply.mutate(),
      }}
      onDiscard={() => structure.discard(id)}
    >
      {apply.error && <ErrorCallout title={unchangedTitle(apply.error)} error={apply.error} />}
    </ChangesBar>
  );
}
