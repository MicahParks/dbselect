import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";

import { DependencyDirection } from "~/gen/dbselect/v1/dependency_pb";
import { useWorkspace } from "~/workspace/context";
import { kindIcons } from "./dependency-row";
import { LevelList } from "./dependency-sections";
import { useOpen } from "./dependency-tree";
import { fullName, kindLine } from "./graph";
import { callName, kindWord, type Named, opensLevel } from "./model";
import { levelQuery } from "./use-dependents";

/**
 * GraphLists are the two lists of the box selected in the graph, as text: all the graph draws of it and what it
 * does not, each opening to its source and its own list.
 */
export function GraphLists({
  object,
  onGraph,
}: {
  object: Named;
  /** onGraph draws the graph of this object in place of the one shown, where it is not that one already. */
  onGraph?: () => void;
}) {
  const open = useOpen(object);
  const name = object.schema === "" ? callName(object) : `${object.schema}.${callName(object)}`;
  return (
    <div className="dg-lists-body">
      <div className="dg-lists-head">
        <p className="dg-lists-kind">
          <FontAwesomeIcon icon={kindIcons[object.kind]} fixedWidth /> {kindLine(object)}
        </p>
        <h2 className="dg-lists-name mono">{name}</h2>
        <div className="dg-lists-actions">
          {open && (
            <wa-button size="s" appearance="outlined" onClick={open.run}>
              Open{open.name !== "" && <> {open.name}</>}
              <span className="wa-visually-hidden"> {name}</span>
            </wa-button>
          )}
          {onGraph && (
            <wa-button size="s" appearance="plain" onClick={onGraph}>
              Graph from here
              <span className="wa-visually-hidden">: {name}</span>
            </wa-button>
          )}
        </div>
      </div>
      <List object={object} direction={DependencyDirection.USED_BY} title="Used by" />
      <List object={object} direction={DependencyDirection.USES} title="Uses" />
    </div>
  );
}

function List({
  object,
  direction,
  title,
}: {
  object: Named;
  direction: DependencyDirection;
  title: string;
}) {
  const { connection } = useWorkspace();
  const listed = opensLevel(object, direction);
  const read = useQuery({ ...levelQuery(connection.id, object, "", direction), enabled: listed });
  const name = fullName(object);
  return (
    <section className="dg-list" aria-label={`${title}: ${name}`}>
      <h3 className="eyebrow">{title}</h3>
      {listed ? (
        <div className="dep-list">
          <LevelList
            read={read}
            subject={
              direction === DependencyDirection.USED_BY ? `What uses ${name}` : `What ${name} uses`
            }
            root={object}
            column=""
            direction={direction}
            // The graph says under itself what no list holds.
            unseen={false}
          />
        </div>
      ) : (
        <p className="stage-note">The database keeps no such list for a {kindWord(object)}.</p>
      )}
    </section>
  );
}
