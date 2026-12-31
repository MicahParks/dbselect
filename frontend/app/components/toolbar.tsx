import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faEllipsis } from "@fortawesome/sharp-solid-svg-icons/faEllipsis";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useCallback, useId, useLayoutEffect, useRef, useState } from "react";

import { selectedValue } from "~/lib/events";
import { remSize } from "~/lib/narrow";
import { fitting } from "./toolbar-fit";

/** ToolChoice is one item of a tool that opens a menu. */
export interface ToolChoice {
  id: string;
  label: string;
  /** hint is said after the label: a shortcut, or what the choice costs. */
  hint?: string;
  icon?: IconDefinition;
  disabled?: boolean;
  danger?: boolean;
  /** checked marks the choice in effect, where the choices are one setting's values: each then says true or false. */
  checked?: boolean;
  /** stays keeps the menu open once it is picked, where several are picked in a row. */
  stays?: boolean;
  onSelect: () => void;
}

/** Tool is one action of a toolbar: a button while the bar has room for it, an item of More when it has not. */
export interface Tool {
  id: string;
  label: string;
  icon?: IconDefinition;
  /**
   * place is where the tool lives: "pinned" is always a button, "bar" is a button while there is room, and
   * "more" is always under More, where what is seldom wanted waits without taking room. "bar" where unset.
   */
  place?: "pinned" | "bar" | "more";
  /** keep orders what leaves the bar first when it narrows: the lowest goes first. Its place in the bar where unset. */
  keep?: number;
  variant?: "neutral" | "brand" | "danger";
  appearance?: "accent" | "filled" | "outlined" | "plain";
  /** iconOnly draws the button as its icon, named by its label for assistive technology and in a tooltip. */
  iconOnly?: boolean;
  disabled?: boolean;
  loading?: boolean;
  /** why says what the tool does or why it is disabled, in the button's tooltip and under More's item. */
  why?: string;
  /** hint is a shortcut, said in the tooltip and beside More's item. */
  hint?: string;
  /** suffix follows the label on the button alone: a count. */
  suffix?: string;
  /** checked is whether what the tool turns on and off is on, for one whose place is "more". */
  checked?: boolean;
  onSelect?: () => void;
  /** choices make the tool a menu: a dropdown in the bar, a submenu under More. */
  choices?: ToolChoice[];
}

/** ToolSlot is anything else a bar holds between its tools: a filter's form, a switch, a count. It never moves to More. */
export interface ToolSlot {
  id: string;
  slot: ReactNode;
  /** grow lets the slot take the room the bar has left, down to basis. */
  grow?: boolean;
  /** basis is the width in rem the slot keeps when the bar narrows, where it grows. */
  basis?: number;
}

export type ToolbarItem = Tool | ToolSlot;

const isSlot = (item: ToolbarItem): item is ToolSlot => "slot" in item;

/**
 * Toolbar is a row of a screen's actions that fits whatever width it is given: the tools that do not fit move
 * under More, the least kept first, and come back when there is room.
 */
export function Toolbar({
  label,
  items,
  end,
  className,
}: {
  /** label names the toolbar for assistive technology. */
  label: string;
  items: ToolbarItem[];
  /** end is drawn after More, at the bar's far side: a status, a hint. */
  end?: ReactNode;
  className?: string;
}) {
  const uid = useId();
  const bar = useRef<HTMLDivElement>(null);
  const more = useRef<HTMLDivElement>(null);
  const widths = useRef(new Map<string, number>());
  const moreWidth = useRef(0);
  const [folded, setFolded] = useState<ReadonlySet<string>>(new Set());

  const always = items.filter((i): i is Tool => !isSlot(i) && i.place === "more");
  const inBar = items.filter((i) => isSlot(i) || i.place !== "more");
  const key = inBar.map((i) => i.id).join(" ");
  // What the bar holds now, for the observer's callback, which outlives the render that made it.
  const held = useRef({ inBar, alwaysMore: always.length > 0 });
  held.current = { inBar, alwaysMore: always.length > 0 };

  const fit = useCallback(() => {
    const row = bar.current;
    if (!row) {
      return;
    }
    const rem = remSize();
    for (const el of row.children) {
      const id = (el as HTMLElement).dataset.tool;
      const width = (el as HTMLElement).offsetWidth;
      if (id && width > 0) {
        widths.current.set(id, width);
      }
    }
    const shown = more.current !== null && more.current.offsetWidth > 0;
    if (shown) {
      moreWidth.current = more.current!.offsetWidth;
    }
    const gap = parseFloat(getComputedStyle(row).columnGap) || 0;
    const next = fitting({
      // The room the tools would have were More not drawn.
      room: row.clientWidth + (shown ? moreWidth.current + gap : 0),
      gap,
      more: moreWidth.current || 2.5 * rem,
      alwaysMore: held.current.alwaysMore,
      items: held.current.inBar.map((item, index) => ({
        id: item.id,
        width:
          isSlot(item) && item.grow ? (item.basis ?? 12) * rem : (widths.current.get(item.id) ?? 0),
        keep: isSlot(item) || item.place === "pinned" ? Infinity : (item.keep ?? -index),
      })),
    });
    setFolded((before) =>
      before.size === next.size && [...next].every((id) => before.has(id)) ? before : next,
    );
  }, []);

  // The bar is fitted again whenever it, or anything in it, changes size: a window resized, a label that grew.
  useLayoutEffect(() => {
    const row = bar.current;
    if (!row) {
      return;
    }
    fit();
    const observer = new ResizeObserver(fit);
    observer.observe(row);
    for (const el of row.children) {
      observer.observe(el);
    }
    return () => observer.disconnect();
  }, [fit, key, always.length]);

  const overflow = [...inBar.filter((i): i is Tool => !isSlot(i) && folded.has(i.id)), ...always];
  const domId = (id: string) => `${uid}${id}`;
  const select = (event: Event) => {
    const value = selectedValue(event);
    for (const tool of items) {
      if (isSlot(tool)) {
        continue;
      }
      if (tool.id === value) {
        tool.onSelect?.();
        return;
      }
      const choice = tool.choices?.find((c) => `${tool.id}/${c.id}` === value);
      if (choice) {
        if (choice.stays) {
          event.preventDefault();
        }
        choice.onSelect();
        return;
      }
    }
  };

  return (
    <div role="toolbar" aria-label={label} className={`toolbar ${className ?? ""}`}>
      <div ref={bar} className="toolbar-items">
        {inBar.map((item) =>
          isSlot(item) ? (
            <div
              key={item.id}
              data-tool={item.id}
              className={item.grow ? "toolbar-item toolbar-grow" : "toolbar-item"}
              style={item.grow ? { flexBasis: `${item.basis ?? 12}rem`, minWidth: 0 } : undefined}
            >
              {item.slot}
            </div>
          ) : (
            <div
              key={item.id}
              data-tool={item.id}
              className="toolbar-item"
              hidden={folded.has(item.id)}
            >
              <ToolButton tool={item} id={domId(item.id)} onSelect={select} />
            </div>
          ),
        )}
      </div>
      {overflow.length > 0 && (
        <div ref={more} className="toolbar-more">
          <wa-dropdown placement="bottom-end" onwa-select={select}>
            <wa-button slot="trigger" size="s" appearance="plain" id={domId("more")}>
              <FontAwesomeIcon icon={faEllipsis} />
              <span className="wa-visually-hidden">More</span>
            </wa-button>
            {overflow.map((tool) => (
              <ToolMenuItem key={tool.id} tool={tool} />
            ))}
          </wa-dropdown>
          <wa-tooltip for={domId("more")}>More</wa-tooltip>
        </div>
      )}
      {end && <div className="toolbar-end">{end}</div>}
    </div>
  );
}

function ToolButton({
  tool,
  id,
  onSelect,
}: {
  tool: Tool;
  id: string;
  onSelect: (event: Event) => void;
}) {
  const tip = [tool.why || (tool.iconOnly ? tool.label : ""), tool.hint && `(${tool.hint})`]
    .filter(Boolean)
    .join(" ");
  const face = (
    <>
      {tool.icon && !tool.iconOnly && (
        <span slot="start">
          <FontAwesomeIcon icon={tool.icon} />
        </span>
      )}
      {tool.icon && tool.iconOnly && <FontAwesomeIcon icon={tool.icon} />}
      {tool.iconOnly ? <span className="wa-visually-hidden">{tool.label}</span> : tool.label}
      {tool.suffix}
    </>
  );
  const button = {
    id,
    size: "s" as const,
    variant: tool.variant,
    appearance: tool.appearance ?? "plain",
    disabled: tool.disabled,
    loading: tool.loading,
  };
  return (
    <>
      {tool.choices ? (
        <wa-dropdown onwa-select={onSelect}>
          <wa-button slot="trigger" with-caret {...button}>
            {face}
          </wa-button>
          {tool.choices.map((choice) => (
            <ChoiceItem key={choice.id} value={`${tool.id}/${choice.id}`} choice={choice} />
          ))}
        </wa-dropdown>
      ) : (
        <wa-button {...button} onClick={tool.onSelect}>
          {face}
        </wa-button>
      )}
      {tip !== "" && <wa-tooltip for={id}>{tip}</wa-tooltip>}
    </>
  );
}

/** Reasoned is a menu item's name with, under it, why the item is off: nothing is hidden for want of a reason. */
export function Reasoned({ why, children }: { why?: string; children: ReactNode }) {
  return (
    <span className="tool-menu-label">
      {children}
      {why && <span className="tool-menu-why text-quiet">{why}</span>}
    </span>
  );
}

function ToolMenuItem({ tool }: { tool: Tool }) {
  return (
    <wa-dropdown-item
      value={tool.choices ? "" : tool.id}
      type={tool.checked === undefined ? undefined : "checkbox"}
      checked={tool.checked}
      disabled={tool.disabled}
      variant={tool.variant === "danger" ? "danger" : undefined}
    >
      {tool.icon && (
        <span slot="icon">
          <FontAwesomeIcon icon={tool.icon} fixedWidth />
        </span>
      )}
      <Reasoned why={tool.why}>{tool.label}</Reasoned>
      {tool.hint && (
        <span slot="details" className="text-quiet">
          {tool.hint}
        </span>
      )}
      {tool.choices?.map((choice) => (
        <ChoiceItem
          key={choice.id}
          slot="submenu"
          value={`${tool.id}/${choice.id}`}
          choice={choice}
        />
      ))}
    </wa-dropdown-item>
  );
}

function ChoiceItem({ choice, value, slot }: { choice: ToolChoice; value: string; slot?: string }) {
  return (
    <wa-dropdown-item
      slot={slot}
      value={value}
      type={choice.checked === undefined ? undefined : "checkbox"}
      checked={choice.checked}
      disabled={choice.disabled}
      variant={choice.danger ? "danger" : undefined}
    >
      {choice.icon && (
        <span slot="icon">
          <FontAwesomeIcon icon={choice.icon} fixedWidth />
        </span>
      )}
      {choice.label}
      {choice.hint && (
        <span slot="details" className="text-quiet">
          {choice.hint}
        </span>
      )}
    </wa-dropdown-item>
  );
}
