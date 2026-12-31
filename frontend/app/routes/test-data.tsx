import { faFlaskVial } from "@fortawesome/sharp-solid-svg-icons/faFlaskVial";
import { useEffect } from "react";
import { useLocation, useNavigate } from "react-router";

import { EmptyState } from "~/components/feedback";
import { testDataWhy } from "~/test-data/entry";
import { testData } from "~/test-data/store";
import { TestDataView } from "~/test-data/view";
import { useWorkspace } from "~/workspace/context";
import { testDataHref, testDataTabId } from "~/workspace/store";
import type { Route } from "./+types/test-data";

/** TestDataTab makes rows for a schema's tables. A table's own actions open it with that table checked alone. */
export default function TestDataTab({ params: { schema } }: Route.ComponentProps) {
  const { connection, store: tabs } = useWorkspace();
  const navigate = useNavigate();
  const location = useLocation();
  const table = (location.state as { table?: string } | null)?.table;
  const why = testDataWhy(connection);
  useEffect(() => {
    const tab = tabs.openTestData(schema);
    if (why !== "") {
      return;
    }
    testData(connection.id, tab.id).open(
      { connectionId: connection.id, schema },
      tab.recipe,
      (recipe) => tabs.keepRecipe(tab.id, recipe),
      table,
    );
    // The table is asked for once: going back to this address later leaves the plan as it is.
    if (table !== undefined) {
      void navigate(testDataHref(connection.id, schema), { replace: true, state: null });
    }
  }, [tabs, connection.id, schema, table, why, navigate]);

  if (why !== "") {
    return (
      <div className="tab-pane">
        <div className="pane-state">
          <EmptyState icon={faFlaskVial} title="Nothing is filled here">
            {why}
          </EmptyState>
        </div>
      </div>
    );
  }
  return (
    <TestDataView
      key={schema}
      store={testData(connection.id, testDataTabId(schema))}
      schema={schema}
    />
  );
}
