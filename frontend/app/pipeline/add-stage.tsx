import "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import type WaCombobox from "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import { useEffect, useRef } from "react";

import type { PipelineOperator } from "~/gen/dbselect/v1/pipeline_pb";

/** AddStage is the list of the stages the server knows: picking one writes it. */
export function AddStage({
  label,
  operators,
  disabled,
  autoFocus,
  onAdd,
  onCancel,
}: {
  label: string;
  operators: readonly PipelineOperator[];
  /** disabled is why no stage can be added now. */
  disabled: string;
  autoFocus?: boolean;
  onAdd: (operator: PipelineOperator) => void;
  /** onCancel takes away a row that Escape leaves. */
  onCancel?: () => void;
}) {
  const box = useRef<WaCombobox>(null);
  useEffect(() => {
    if (autoFocus) {
      void box.current?.updateComplete.then(() => box.current?.focus());
    }
  }, [autoFocus]);
  return (
    <div
      className="stage-add"
      onKeyDown={(event) => {
        if (event.key === "Escape" && onCancel && !box.current?.open) {
          event.stopPropagation();
          onCancel();
        }
      }}
    >
      <wa-combobox
        ref={(el: WaCombobox | null) => {
          box.current = el;
        }}
        size="s"
        label={label}
        className="mono-value"
        placeholder="$match, $group, $lookup…"
        hint={disabled}
        disabled={disabled !== ""}
        value=""
        onInput={(e) => {
          const picked = (e.target as WaCombobox).value;
          const operator = operators.find((o) => o.name === picked);
          if (operator) {
            (e.target as WaCombobox).value = "";
            onAdd(operator);
          }
        }}
      >
        {operators.map((o) => (
          <wa-option key={o.name} value={o.name} label={o.name}>
            <span className="mono">{o.name}</span>
            <span slot="end" className="stage-add-says text-quiet">
              {o.summary}
              {o.note && ` (${o.note})`}
            </span>
          </wa-option>
        ))}
      </wa-combobox>
    </div>
  );
}
