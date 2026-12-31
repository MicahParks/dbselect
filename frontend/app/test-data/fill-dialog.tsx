import { DangerDialog } from "~/components/danger-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { markOf } from "~/lib/mark";
import { label } from "~/lib/session";
import { countOf, formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { blocked, blockedWhy, totalOf } from "./model";
import type { TestData, TestDataState } from "./store";
import { heldText } from "./table-item";

/**
 * FillDialog is the one question before a fill: which connection it writes, and the rows each table holds and is
 * given, counted as it opens. Where rows are there already, or the connection confirms writes, its name is typed.
 */
export function FillDialog({
  store,
  state,
  schema,
  onHidden,
}: {
  store: TestData;
  state: TestDataState;
  schema: string;
  /** onHidden is told once it has gone, since nothing behind it takes the keyboard before then. */
  onHidden: () => void;
}) {
  const { connection } = useWorkspace();
  const { plan, planning, planError, asking } = state;
  const total = totalOf(plan);
  const tables = countOf(total.tables, "table");
  const wrong = blocked(plan);
  const typedName = plan?.typedName ?? "";
  const failed = planError !== undefined;
  // Those that hold rows come first: they are what a wrong connection would be known by.
  const filled = (plan?.tables ?? [])
    .filter((t) => t.filled)
    .sort((a, b) => Number(b.heldRows > 0n) - Number(a.heldRows > 0n));
  const facts: [string, string][] = [
    connection.file === ""
      ? ["Host", `${connection.host}:${connection.port}`]
      : ["File", connection.file],
    ["Database", connection.database],
    ["Schema", schema],
  ];
  return (
    <DangerDialog
      open={asking}
      label={`Fill ${tables} in ${label(connection)}`}
      danger={false}
      waiting={planning || failed || wrong.length > 0 || total.tables === 0}
      lead={
        <span className="gen-connection">
          <span className="chip chip-name mark-chip" {...markOf(connection.color)}>
            {label(connection)}
          </span>
          {connection.confirmWrites && <span className="chip">confirm writes</span>}
        </span>
      }
      facts={[]}
      factsLabel=""
      typed={
        // Asked while the rows are counted again too, since the dialog looks for its first field as it opens.
        typedName !== ""
          ? {
              name: typedName,
              label: `Type ${typedName}, the ${connection.savedName === "" ? "database" : "connection"}'s name, to add ${countOf(total.rows, "row")} to it`,
            }
          : undefined
      }
      action={
        !planning && typedName === ""
          ? `Fill ${formatCount(total.tables)} empty ${total.tables === 1 ? "table" : "tables"}`
          : `Fill ${tables}`
      }
      detail={
        <>
          <dl className="fact-tiles">
            {facts.map(([name, value]) => (
              <div key={name} className="fact-tile">
                <dt className="eyebrow">{name}</dt>
                <dd className="mono">{value}</dd>
              </div>
            ))}
          </dl>
          {planning ? (
            <Busy>Counting the rows there…</Busy>
          ) : failed ? (
            <ErrorCallout
              title="The rows could not be counted"
              error={planError}
              onRetry={() => store.question()}
            />
          ) : (
            <>
              <div
                className="data-table-scroll gen-counts"
                tabIndex={0}
                role="group"
                aria-label="Rows to add, by table"
              >
                <table className="data-table">
                  <caption>Rows to add</caption>
                  <thead>
                    <tr>
                      <th scope="col">Table</th>
                      <th scope="col" className="data-table-num">
                        Holds now
                      </th>
                      <th scope="col" className="data-table-num">
                        Adds
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {filled.map((t) => (
                      <tr key={t.name}>
                        <td>
                          <span className="mono">{t.name}</span>{" "}
                          {t.heldRows > 0n && <span className="chip">holds rows</span>}
                        </td>
                        <td className="data-table-num mono">{heldText(t)}</td>
                        <td className="data-table-num mono">{formatCount(t.rows)}</td>
                      </tr>
                    ))}
                  </tbody>
                  <tfoot>
                    <tr>
                      <th scope="row">Total</th>
                      <td></td>
                      <td className="data-table-num mono">{formatCount(total.rows)}</td>
                    </tr>
                  </tfoot>
                </table>
              </div>
              {wrong.length > 0 && <p className="field-error">{blockedWhy(wrong)}</p>}
              <p className="stage-note">
                {filled.some((t) => t.rows > 100n)
                  ? "100 rows a table are tried first and rolled back. Then every row is added in one transaction, or none is."
                  : "Every row is added in one transaction, or none is."}{" "}
                Nothing is deleted.
                {total.triggers > 0 &&
                  ` ${countOf(total.triggers, "trigger fires", "triggers fire")} for every row.`}
              </p>
            </>
          )}
        </>
      }
      onConfirm={() => store.fill(typedName)}
      onClose={() => {
        store.set({ asking: false });
        onHidden();
      }}
    />
  );
}
