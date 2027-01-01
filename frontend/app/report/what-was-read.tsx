import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { faCircleInfo } from "@fortawesome/sharp-solid-svg-icons/faCircleInfo";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

import type { IndexReport, LogReader, ReportGap } from "~/gen/dbselect/v1/index_report_pb";
import { engineName } from "~/lib/engine";
import { countOf } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { ageText, dayText, gapTitle, noCounters } from "./model";

function Tile({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="fact-tile">
      <dt className="eyebrow">{name}</dt>
      <dd>{children}</dd>
    </div>
  );
}

/** Gap is a part that was not read: the database's words, and what would allow it, which is the customer's to run. */
export function Gap({ gap }: { gap: ReportGap }) {
  return (
    <wa-callout variant="warning" size="s">
      <span slot="icon">
        <FontAwesomeIcon icon={faTriangleExclamation} />
      </span>
      <div className="report-gap">
        <strong>{gapTitle(gap)}</strong>
        <p>{gap.message}</p>
        {gap.remedy !== "" && (
          <>
            <Remedy
              title={gap.setting ? "The setting that turns it on" : "The grant that allows it"}
              sql={gap.remedy}
            />
            <p>{gap.cost !== "" && `${gap.cost} `}dbSelect does not run this.</p>
          </>
        )}
      </div>
    </wa-callout>
  );
}

/** Remedy is a statement that only the customer runs. */
export function Remedy({ title, sql }: { title: string; sql: string }) {
  return (
    <>
      <div className="finding-side-head">
        <span className="eyebrow">{title}</span>
        <wa-copy-button value={sql} copy-label="Copy the statement"></wa-copy-button>
      </div>
      <wa-textarea
        className="mono-value label-hidden"
        label={title}
        size="s"
        readonly
        rows={1}
        resize="auto"
        value={sql}
      ></wa-textarea>
    </>
  );
}

export function Note({ warns, children }: { warns?: boolean; children: ReactNode }) {
  return (
    <wa-callout variant={warns ? "warning" : "neutral"} size="s">
      <span slot="icon">
        <FontAwesomeIcon icon={warns ? faTriangleExclamation : faCircleInfo} />
      </span>
      {children}
    </wa-callout>
  );
}

/** Readers are what reads the server's log of changes, each of which may be a replica: only the customer knows. */
function Readers({
  readers,
  notReplicas,
  onSay,
}: {
  readers: readonly LogReader[];
  notReplicas: readonly string[];
  onSay: (name: string, replica: boolean) => void;
}) {
  // A name is a login and its host, so several sessions may share one.
  const names = [...new Set(readers.map((r) => r.name))];
  const sessions = (name: string) => readers.filter((r) => r.name === name).length;
  return (
    <Note>
      <div className="report-gap">
        <strong>Sessions that read this server’s binary log as a replica does</strong>
        <p>
          A backup or a copier of changes can do so too. Check the ones that are no replica and run
          again: no DROP is then held back for them.
        </p>
        {names.map((name) => (
          <wa-checkbox
            key={name}
            size="s"
            checked={notReplicas.includes(name)}
            onInput={(e) => onSay(name, !(e.target as WaCheckbox).checked)}
          >
            <span className="mono">{name}</span>
            {sessions(name) > 1
              ? `, ${sessions(name)} sessions, none a replica`
              : " is not a replica"}
          </wa-checkbox>
        ))}
      </div>
    </Note>
  );
}

/** WhatWasRead is how much the report knows: the server, since when it has counted, and what it would not say. */
export function WhatWasRead({
  report,
  replicas,
  notReplicas,
  onSay,
}: {
  report: IndexReport;
  replicas: number;
  /** notReplicas are the readers of the server's log that the customer said are none, and onSay says it of one. */
  notReplicas: readonly string[];
  onSay: (name: string, replica: boolean) => void;
}) {
  const { connection } = useWorkspace();
  const engine = engineName(connection.engine);
  const use = report.indexUse;
  const queries = report.queries;
  const read = report.readTime;
  const age = use?.sinceTime && read ? ageText(use.sinceTime, read) : "";
  const others = (use?.counted ?? 0) - 1;
  const alone = (use?.replicas ?? 0) > 0 && replicas === 0;
  const nothing = noCounters(report, connection.engine);
  return (
    <section className="report-section" aria-labelledby="report-read">
      <div className="section-head">
        <h2 id="report-read" tabIndex={-1}>
          What was read
        </h2>
      </div>
      <dl className="fact-tiles">
        <Tile name="Server">
          <span className="mono">
            {engine} {connection.serverVersion}
          </span>
        </Tile>
        {use?.kept && (
          <Tile name="Index use counted since">
            {!use.read
              ? "Not read"
              : use.sinceTime
                ? `${dayText(use.sinceTime)}, ${age}`
                : `Not kept by ${engine}`}
          </Tile>
        )}
        {use?.kept && (
          <Tile name="Query statistics since">
            {!queries
              ? "Not read"
              : queries.sinceTime
                ? dayText(queries.sinceTime)
                : `Not kept by ${engine}`}
          </Tile>
        )}
        {use?.read && (
          <Tile name="Servers counted">
            {others > 0 ? `This server and ${countOf(others, "replica")}` : "This server"}
          </Tile>
        )}
        <Tile name="Schemas">
          <span className="mono">
            {report.schemas.length > 4
              ? countOf(report.schemas.length, "schema")
              : report.schemas.join(", ")}
          </span>
        </Tile>
        <Tile name="Indexes">
          {countOf(report.indexCount, "index", "indexes")} of {countOf(report.tableCount, "table")}
        </Tile>
      </dl>
      {report.gaps.map((gap, i) => (
        <Gap key={i} gap={gap} />
      ))}
      {use?.young && (
        <Note>
          The counters began {age} ago. An index is called unused only after 30 days, so no unused
          index below has a DROP yet.
        </Note>
      )}
      {alone ? (
        <Note warns>
          This server has {countOf(use?.replicas ?? 0, "replica")} and none is counted. An index
          read only on a replica looks unused here, so no DROP is written. Tick them under Replicas
          and run again.
        </Note>
      ) : (
        use?.held && !use.young && <Note warns>{use.held} No unused index below has a DROP.</Note>
      )}
      {use && use.logReaders.length > 0 && (
        <Readers readers={use.logReaders} notReplicas={notReplicas} onSay={onSay} />
      )}
      {report.notes.map((note) => (
        <Note key={note}>{note}</Note>
      ))}
      {nothing !== "" && <Note>{nothing}</Note>}
    </section>
  );
}
