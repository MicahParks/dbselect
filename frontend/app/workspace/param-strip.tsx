import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaDropdownItem from "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import {
  Fragment,
  useEffect,
  useId,
  useImperativeHandle,
  useRef,
  type ReactNode,
  type Ref,
} from "react";

import { Reasoned } from "~/components/toolbar";
import type { Engine } from "~/gen/dbselect/v1/connection_pb";
import { Misplacement } from "~/gen/dbselect/v1/dbselect_service_pb";
import { ParameterType } from "~/gen/dbselect/v1/result_pb";
import { engineName } from "~/lib/engine";
import { selectedValue, typed } from "~/lib/events";
import {
  choiceOf,
  parameterOf,
  placeholder,
  TYPES,
  type Asked,
  type Needs,
  type Parameter,
  type Parameters,
} from "./parameters";

export interface ParamStripHandle {
  focus(): void;
}

/**
 * ParamStrip asks for the values of a query's :name parameters, under its editor: a field for each, and a menu of
 * how it is sent. needs are those the last run was refused for. onRun runs what the tab last ran, with the focus
 * left in the field, so that the next value is typed over the last.
 */
export function ParamStrip({
  ref,
  engine,
  asked,
  values,
  needs,
  onChange,
  onRun,
  onLeave,
}: {
  ref?: Ref<ParamStripHandle>;
  engine: Engine;
  asked: Asked[];
  values: Parameters;
  needs: Needs | null;
  onChange: (name: string, change: Partial<Parameter>) => void;
  onRun: () => void;
  onLeave: () => void;
}) {
  const uid = useId();
  const fields = useRef(new Map<string, WaInput>());
  const first = asked[0]?.name;
  useImperativeHandle(ref, () => ({
    focus() {
      if (first !== undefined) {
        fields.current.get(first)?.focus();
      }
    },
  }));
  const round = needs?.round;
  useEffect(() => {
    if (!needs) {
      return;
    }
    const wanted = asked.find(
      ({ name }) => needs.missing.includes(name) || needs.unreadable.includes(name),
    );
    const field = wanted && fields.current.get(wanted.name);
    // A field that came with the refusal has nothing to focus until it is drawn.
    void field?.updateComplete.then(() => {
      field.focus();
      field.scrollIntoView({ block: "nearest" });
    });
    // The focus is asked for once a refusal: a field seen to leaves it where it is.
  }, [round]);
  const missing = needs?.missing ?? [];
  const unreadable = needs?.unreadable ?? [];
  const warnings = asked
    .map((a) => ({ name: a.name, says: warningOf(a, parameterOf(values, a.name), engine) }))
    .filter((w) => w.says !== null);
  const onStatement = warnings.findIndex(
    (w) => asked.find((a) => a.name === w.name)?.misplacement === Misplacement.STATEMENT,
  );
  const shownWarnings = warnings.filter(
    (w, i) =>
      i === onStatement ||
      asked.find((a) => a.name === w.name)?.misplacement !== Misplacement.STATEMENT,
  );
  return (
    <div className="query-params" role="group" aria-label="Parameters">
      <div className="query-params-fields">
        <div className="query-params-head">
          <span id={uid} className="eyebrow" tabIndex={0}>
            Parameters
          </span>
          <wa-tooltip for={uid}>
            Each value is sent to the database as a parameter, never put into the text. Values are
            kept in memory only, until this tab closes or the page reloads: a saved query and the
            history keep the names alone.
          </wa-tooltip>
          {missing.length > 0 && (
            <span className="chip chip-highlight">{missing.length} to fill</span>
          )}
        </div>
        {asked.map(({ name }) => (
          <Field
            key={name}
            ref={(el) => {
              if (el) {
                fields.current.set(name, el);
              } else {
                fields.current.delete(name);
              }
            }}
            name={name}
            value={parameterOf(values, name)}
            marked={missing.includes(name) || unreadable.includes(name)}
            warned={warnings.some((w) => w.name === name)}
            onChange={(change) => onChange(name, change)}
            onRun={onRun}
            onLeave={onLeave}
          />
        ))}
      </div>
      <div role="status" className="query-params-said">
        {missing.length > 0 && (
          <p>
            Nothing ran.{" "}
            {missing.length === 1 ? (
              <>
                <code>{placeholder(missing[0]!)}</code> has no value: type one, or choose NULL or
                Empty text from its menu.
              </>
            ) : (
              <>
                {missing.length} parameters have no value: <Names names={missing} />.
              </>
            )}
          </p>
        )}
        {unreadable.map((name) => (
          <p key={name} className="field-error">
            {missing.length === 0 && "Nothing ran. "}
            <Unreadable name={name} value={parameterOf(values, name)} />
          </p>
        ))}
      </div>
      {shownWarnings.map(({ name, says }) => (
        <wa-callout key={name} variant="warning" size="s" className="query-params-warning">
          <span slot="icon">
            <FontAwesomeIcon icon={faTriangleExclamation} />
          </span>
          {says}
        </wa-callout>
      ))}
    </div>
  );
}

function Names({ names }: { names: string[] }) {
  return names.map((name, i) => (
    <Fragment key={name}>
      {i > 0 && ", "}
      <code>{placeholder(name)}</code>
    </Fragment>
  ));
}

/** Unreadable says why a value was not sent. The value is the page's own: the server names only its parameter. */
function Unreadable({ name, value }: { name: string; value: Parameter }) {
  const is = (
    <>
      <code>{placeholder(name)}</code> is {choiceOf(value.type).label}, and{" "}
      <code>{value.text}</code>
    </>
  );
  switch (value.type) {
    case ParameterType.NUMBER:
      return <>{is} is not a number.</>;
    case ParameterType.BOOLEAN:
      return <>{is} is not true or false.</>;
    default:
      return (
        <>
          {is} is not a date as {choiceOf(value.type).asks}.
        </>
      );
  }
}

/** warningOf is why the database may refuse a parameter where it stands, or nothing. It stops no run. */
function warningOf(
  { name, misplacement }: Asked,
  value: Parameter,
  engine: Engine,
): ReactNode | null {
  switch (misplacement) {
    case Misplacement.NAME:
      return (
        <>
          <code>{placeholder(name)}</code> stands where a name goes. A parameter carries a value,
          never a table's or a column's name: type the name into the query.
        </>
      );
    case Misplacement.LIST:
      return value.blank === undefined && value.text.includes(",") ? (
        <>
          <code>{placeholder(name)}</code> is sent as one value, so{" "}
          <code>IN ({placeholder(name)})</code> matches <code>{value.text}</code> as a whole and no
          list. Write one parameter for each value:{" "}
          <code>
            IN ({placeholder(name)}1, {placeholder(name)}2)
          </code>
          .
        </>
      ) : null;
    case Misplacement.STATEMENT:
      return (
        <>
          This statement can't take parameters on {engineName(engine)}. Put the value into the text.
        </>
      );
    default:
      return null;
  }
}

function Field({
  ref,
  name,
  value,
  marked,
  warned,
  onChange,
  onRun,
  onLeave,
}: {
  ref: (el: WaInput | null) => void;
  name: string;
  value: Parameter;
  marked: boolean;
  warned: boolean;
  onChange: (change: Partial<Parameter>) => void;
  onRun: () => void;
  onLeave: () => void;
}) {
  const type = choiceOf(value.type);
  const word = value.blank === "null" ? "NULL" : value.blank === "empty" ? "Empty" : type.label;
  const pick = (event: Event) => {
    const picked = selectedValue(event);
    const blank = picked === "null" || picked === "empty" ? picked : undefined;
    const next: Parameter = blank
      ? { type: value.type, text: "", blank: value.blank === blank ? undefined : blank }
      : { ...value, type: Number(picked) as ParameterType };
    // An item flips its own check as it is picked, the one in effect too.
    for (const item of (event.currentTarget as Element).querySelectorAll<WaDropdownItem>(
      "wa-dropdown-item",
    )) {
      item.checked = item.value === next.blank || item.value === String(next.type);
    }
    onChange(next);
  };
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.isComposing || event.altKey || event.ctrlKey || event.metaKey) {
      return;
    }
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      (event.currentTarget as WaInput).select();
      onRun();
    } else if (event.key === "Escape") {
      event.preventDefault();
      onLeave();
    }
  };
  return (
    <div className="query-param" data-marked={marked || undefined}>
      <wa-input
        ref={ref}
        size="s"
        className="mono-value label-hidden"
        label={`Value of ${placeholder(name)}`}
        autocomplete="off"
        autocapitalize="off"
        spellcheck={false}
        placeholder={
          value.blank === "null" ? "NULL" : value.blank === "empty" ? "empty text" : type.asks
        }
        value={value.text}
        onInput={(e) => onChange({ text: typed(e), blank: undefined })}
        onKeyDown={onKeyDown}
      >
        <span slot="start" className="mono query-param-name" aria-hidden="true">
          {warned && <FontAwesomeIcon icon={faTriangleExclamation} />}
          {placeholder(name)}
        </span>
      </wa-input>
      <wa-dropdown size="s" placement="bottom-end" onwa-select={pick}>
        <wa-button slot="trigger" size="s" appearance="plain" with-caret>
          <span className="wa-visually-hidden">Type of {placeholder(name)}, </span>
          {word}
        </wa-button>
        <span className="eyebrow menu-label">Send as</span>
        {TYPES.map((t) => (
          <wa-dropdown-item
            key={t.type}
            value={String(t.type)}
            type="checkbox"
            checked={t.type === type.type}
          >
            <Reasoned why={t.hint}>{t.label}</Reasoned>
          </wa-dropdown-item>
        ))}
        <span className="eyebrow menu-label">Without a value</span>
        <wa-dropdown-item value="null" type="checkbox" checked={value.blank === "null"}>
          NULL
        </wa-dropdown-item>
        <wa-dropdown-item value="empty" type="checkbox" checked={value.blank === "empty"}>
          Empty text
        </wa-dropdown-item>
      </wa-dropdown>
    </div>
  );
}
