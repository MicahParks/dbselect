import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faBolt } from "@fortawesome/sharp-solid-svg-icons/faBolt";
import { faBox } from "@fortawesome/sharp-solid-svg-icons/faBox";
import { faCalculator } from "@fortawesome/sharp-solid-svg-icons/faCalculator";
import { faCalendar } from "@fortawesome/sharp-solid-svg-icons/faCalendar";
import { faCube } from "@fortawesome/sharp-solid-svg-icons/faCube";
import { faEye } from "@fortawesome/sharp-solid-svg-icons/faEye";
import { faFunction } from "@fortawesome/sharp-solid-svg-icons/faFunction";
import { faGears } from "@fortawesome/sharp-solid-svg-icons/faGears";
import { faKey } from "@fortawesome/sharp-solid-svg-icons/faKey";
import { faLayerGroup } from "@fortawesome/sharp-solid-svg-icons/faLayerGroup";
import { faLink } from "@fortawesome/sharp-solid-svg-icons/faLink";
import { faListOl } from "@fortawesome/sharp-solid-svg-icons/faListOl";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faShapes } from "@fortawesome/sharp-solid-svg-icons/faShapes";
import { faSquareCheck } from "@fortawesome/sharp-solid-svg-icons/faSquareCheck";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

import {
  type Dependency,
  DependencyEvidence,
  DependencyKind,
} from "~/gen/dbselect/v1/dependency_pb";
import { kindWord, type Named, written } from "./model";

/** kindIcons are the kinds' icons, which always stand beside the kind's word. */
export const kindIcons: Record<DependencyKind, IconDefinition> = {
  [DependencyKind.UNSPECIFIED]: faCube,
  [DependencyKind.TABLE]: faTable,
  [DependencyKind.VIEW]: faEye,
  [DependencyKind.MATERIALIZED_VIEW]: faLayerGroup,
  [DependencyKind.KEY]: faKey,
  [DependencyKind.FOREIGN_KEY]: faLink,
  [DependencyKind.CHECK]: faSquareCheck,
  [DependencyKind.INDEX]: faMagnifyingGlass,
  [DependencyKind.TRIGGER]: faBolt,
  [DependencyKind.GENERATED_COLUMN]: faCalculator,
  [DependencyKind.FUNCTION]: faFunction,
  [DependencyKind.PROCEDURE]: faGears,
  [DependencyKind.PACKAGE]: faBox,
  [DependencyKind.EVENT]: faCalendar,
  [DependencyKind.SEQUENCE]: faListOl,
  [DependencyKind.TYPE]: faShapes,
  [DependencyKind.OTHER]: faCube,
};

/** NAMED_WHY is what a dependency found in a text is worth. */
export const NAMED_WHY =
  "Found by reading its text. The database does not record it, so it can be wrong or incomplete.";

/** DependencyRow is one thing that uses another, or is used: its kind, its name, and how that is known. */
export function DependencyRow({
  dependency: d,
  home,
  after = "",
  uses = "",
  children,
}: {
  dependency: Dependency;
  /** home is the object the list is of: what is on it is not said to be. */
  home: Named | undefined;
  /** after follows the name: the column of it that is used. */
  after?: string;
  uses?: string;
  children?: ReactNode;
}) {
  if (!d.object) {
    return null;
  }
  const { name, on } = written(d.object, home);
  return (
    <span className="dep-row">
      <span className="dep-kind">
        <FontAwesomeIcon icon={kindIcons[d.object.kind]} fixedWidth /> {kindWord(d.object)}
      </span>{" "}
      <span className="dep-name mono">
        {name}
        {after}
      </span>{" "}
      {on !== "" && (
        <span className="text-quiet">
          on <span className="mono">{on}</span>{" "}
        </span>
      )}
      {uses !== "" && <span className="text-quiet">{uses} </span>}
      {d.note !== "" && <span className="text-quiet">{d.note} </span>}
      <span className="dep-known">
        {d.evidence === DependencyEvidence.NAMED ? (
          <span className="chip" title={NAMED_WHY}>
            named in its source
          </span>
        ) : (
          <span className="chip chip-quiet" title="The database records this.">
            recorded
          </span>
        )}
        {children}
      </span>
    </span>
  );
}
