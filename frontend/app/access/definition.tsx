import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import { faEye } from "@fortawesome/sharp-solid-svg-icons/faEye";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { type RelationDetails, RelationKind } from "~/gen/dbselect/v1/catalog_pb";
import { SqlText } from "~/table/sql-text";

/** AccessDefinition is the tab of what an Access database names and holds no rows of: a saved query, or a linked table. */
export function AccessDefinition({ relation: r }: { relation: RelationDetails }) {
  const query = r.kind === RelationKind.VIEW;
  return (
    <div className="tab-pane">
      <header className="pane-head table-head">
        <FontAwesomeIcon icon={query ? faEye : faPlug} className="table-head-icon" fixedWidth />
        <h1 className="pane-title table-title mono" title={r.name}>
          <span className="truncate">{r.name}</span>
        </h1>
        <span className="chip table-kind">{query ? "saved query" : "linked table"}</span>
        <span className="pane-facts">
          {r.definition !== "" && (
            <wa-copy-button value={r.definition} copy-label="Copy"></wa-copy-button>
          )}
        </span>
      </header>
      <p className="pane-note">
        {r.comment}. {query && "It is Access's SQL, which dbSelect shows and does not run. "}
        {r.unreadable}
      </p>
      {r.definition !== "" && (
        <div className="pane-scroll">
          <SqlText text={r.definition} label={`Definition of ${r.name}`} />
        </div>
      )}
    </div>
  );
}

/** isDefinition reports a relation of an Access database that has no rows in it. */
export function isDefinition(relation: RelationDetails): boolean {
  return relation.kind === RelationKind.VIEW || relation.kind === RelationKind.FOREIGN_TABLE;
}
