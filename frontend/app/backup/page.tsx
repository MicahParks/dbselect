import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faFileZipper } from "@fortawesome/sharp-solid-svg-icons/faFileZipper";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { Link } from "react-router";

import { EmptyState } from "~/components/feedback";
import { notify } from "~/components/toast";
import { Facts } from "~/dump/facts";
import { dumpQuery } from "~/dump/model";
import { SearchTables } from "~/dump/search-tables";
import { DumpCallout, DumpChanged } from "~/dump/table-notice";
import { fileName } from "~/files/model";
import { useSetFiles } from "~/files/open";
import type { DataFile } from "~/gen/dbselect/v1/files_pb";
import {
  type Backup,
  BackupKind,
  type BackupSet,
  type Dump,
  DumpState,
  type DumpTable,
  DumpTableState,
} from "~/gen/dbselect/v1/dump_pb";
import { errorMessage, queryClient } from "~/lib/api";
import { countOf, formatBytes, formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { doubtful, sentence } from "./words";

const kinds: Record<BackupKind, string> = {
  [BackupKind.UNSPECIFIED]: "backup",
  [BackupKind.FULL]: "full",
  [BackupKind.DIFFERENTIAL]: "differential",
  [BackupKind.LOG]: "transaction log",
};

/** BackupSaid is This backup: what the file is, whether its tables are of one moment, and what of it is not read. */
export function BackupSaid({ dump, backup }: { dump: Dump; backup: Backup }) {
  const refused = dump.tables.filter((t) => t.state === DumpTableState.REFUSED);
  const less = dump.tables.filter(
    (t) => t.state !== DumpTableState.REFUSED && t.leftColumns.length > 0,
  );
  const cut = dump.tables.filter((t) => t.state === DumpTableState.CUT);
  const doubts = doubtful(dump);
  return (
    <>
      {dump.changed !== "" && <DumpChanged dump={dump} />}
      {dump.state === DumpState.CUT && (
        <DumpCallout variant="danger">
          <p>
            <strong>
              {backup.paths.length > 1 ? "A file of this backup" : fileName(dump.path)} is cut
              short.
            </strong>{" "}
            {cut.length === 0
              ? "The pages of every table are in it."
              : `${countOf(cut.length, "table is", "tables are")} missing rows.`}
          </p>
        </DumpCallout>
      )}
      {dump.state !== DumpState.CUT &&
        backup.sets.slice(backup.set).some((s) => s.cut || s.damaged) && (
          <DumpCallout variant="warning">
            <p>
              <strong>A later backup in these files is cut short or damaged.</strong> This is an
              earlier one, which is whole.
            </p>
          </DumpCallout>
        )}
      <div className="pane-scroll dump-sections">
        <Verdict dump={dump} backup={backup} doubts={doubts.length} />
        <Tiles dump={dump} backup={backup} />
        <p className="stage-note">
          This is a file, not a server. dbSelect reads the database's pages where they lie: nothing
          in it runs, it is never changed, and nothing of it is copied to disk.
        </p>
        <Part title="Read">
          <div className="dump-counts">
            <span className="chip chip-name">{countOf(dump.tables.length, "table")}</span>
            <span className="chip chip-name">{countOf(Number(dump.rows), "row")}</span>
            {dump.views > 0 && (
              <span className="chip chip-name">{countOf(dump.views, "view")}</span>
            )}
            {dump.routines > 0 && (
              <span className="chip chip-name">
                {countOf(
                  dump.routines,
                  "procedure, function, or trigger",
                  "procedures, functions, and triggers",
                )}
              </span>
            )}
          </div>
        </Part>
        {dump.tables.length === 0 ? (
          <EmptyState icon={faTable} title="No table in this backup">
            The database has none of its own.
          </EmptyState>
        ) : (
          <Part title="Search every table">
            <SearchTables dump={dump} />
          </Part>
        )}
        {backup.sets.length > 1 && <Sets dump={dump} backup={backup} />}
        {doubts.length > 0 && (
          <Part
            title="May differ from a restore"
            chip={<span className="chip chip-warning">{formatCount(doubts.length)}</span>}
          >
            <p className="stage-note">
              These were written to while the backup was taken, hold rows of transactions that were
              rolled back, or keep the history of a memory-optimized table. A restore puts that
              right by the backup's log. dbSelect shows each as its pages were copied.
            </p>
            <Listed tables={doubts} />
          </Part>
        )}
        {refused.length > 0 && (
          <Part
            title="Not read"
            chip={<span className="chip chip-warning">{formatCount(refused.length)}</span>}
          >
            <Listed tables={refused} why={(t) => sentence(t.error)} />
          </Part>
        )}
        {less.length > 0 && (
          <Part title="Columns not shown">
            <Listed
              tables={less}
              why={(t) => t.leftColumns.map((c) => `${c.name}: ${sentence(c.why)}`).join(" ")}
            />
          </Part>
        )}
      </div>
    </>
  );
}

function Part({ title, chip, children }: { title: string; chip?: ReactNode; children: ReactNode }) {
  return (
    <section className="dump-part" aria-label={title}>
      <header className="section-head">
        <h2 className="eyebrow">{title}</h2>
        {chip}
      </header>
      {children}
    </section>
  );
}

function Listed({ tables, why }: { tables: DumpTable[]; why?: (table: DumpTable) => string }) {
  const { connection } = useWorkspace();
  return (
    <ul className="dump-found backup-listed">
      {tables.map((t) => (
        <li key={`${t.schema}.${t.name}`}>
          <Link
            to={`/c/${connection.id}/t/${encodeURIComponent(t.schema)}/${encodeURIComponent(t.name)}`}
            className="mono"
          >
            {t.schema}.{t.name}
          </Link>
          {why && <span className="backup-why">{why(t)}</span>}
        </li>
      ))}
    </ul>
  );
}

function Verdict({ dump, backup, doubts }: { dump: Dump; backup: Backup; doubts: number }) {
  const [icon, tone, words] =
    dump.state === DumpState.CUT
      ? ([faTriangleExclamation, "bad", "Cut short."] as const)
      : backup.judging
        ? ([
            faFileZipper,
            "plain",
            "The backup's log is being read. It says which tables a restore would change.",
          ] as const)
        : doubts > 0
          ? ([
              faTriangleExclamation,
              "plain",
              `Whole. ${countOf(doubts, "table", "tables")} may hold other rows than a restore would give.`,
            ] as const)
          : ([
              faCircleCheck,
              "good",
              "Whole, and of one moment: every table holds the rows a restore would give.",
            ] as const);
  return (
    <p className="dump-verdict" data-tone={tone} role="status">
      <FontAwesomeIcon icon={icon} fixedWidth />
      <span>{words}</span>
    </p>
  );
}

function Tiles({ dump, backup }: { dump: Dump; backup: Backup }) {
  const set = backup.sets[backup.set - 1];
  const facts: [string, string][] = [
    ["Taken by", dump.madeBy],
    ["Server", dump.server],
    ["Database", dump.database],
    ["Taken", dump.madeAt],
    ["Kind", set ? kindOf(set) : ""],
    ["Compression", dump.compression],
    ["Size", formatBytes(dump.size)],
    ["Collation", dump.encoding],
    ["Compatibility level", backup.compatibility > 0 ? String(backup.compatibility) : ""],
    ["Read from", backup.paths.map(fileName).join(", ")],
  ];
  return <Facts facts={facts} />;
}

function kindOf(set: BackupSet): string {
  return [
    kinds[set.kind],
    set.copyOnly && "copy only",
    set.encrypted && "encrypted",
    set.files > 1 && `striped over ${set.files} files`,
  ]
    .filter(Boolean)
    .join(", ");
}

/** Sets are the backups the files hold, one of which is open: each other opens in its place. */
function Sets({ dump, backup }: { dump: Dump; backup: Backup }) {
  const { connection } = useWorkspace();
  const setFiles = useSetFiles();
  const shown = backup.sets[backup.set - 1];
  const open = useMutation({
    mutationFn: async (set: number) => {
      const files = backup.paths.map((path) => ({ path, backup: { set } }) as DataFile);
      await setFiles(connection, files);
      await queryClient.invalidateQueries({ queryKey: dumpQuery(connection.id).queryKey });
    },
    onError: (err) => notify(errorMessage(err), "danger", 6000),
  });
  return (
    <Part
      title="Backups in these files"
      chip={<span className="chip">{formatCount(backup.sets.length)}</span>}
    >
      {shown && (
        <p className="stage-note">
          The rows are as of {shown.finished}:{" "}
          {shown.kind === BackupKind.DIFFERENTIAL
            ? "the differential backup, over the full one it is based on."
            : "the full backup alone."}
        </p>
      )}
      <ul className="dump-found backup-sets">
        {backup.sets.map((set, i) => (
          <li key={i}>
            <span className="backup-set">
              {set.database === "" && set.finished === "" ? (
                <>
                  <strong>A backup that can't be read</strong>
                  <span>{sentence(set.refused)}</span>
                </>
              ) : (
                <>
                  <strong>{[set.database, set.finished].filter(Boolean).join(", ")}</strong>
                  <span>
                    {kindOf(set)}
                    {set.name !== "" && ` · ${set.name}`}
                    {set.cut && " · cut short"}
                    {set.refused !== "" && ` · ${sentence(set.refused)}`}
                  </span>
                </>
              )}
            </span>
            {i + 1 === backup.set ? (
              <span className="chip">open</span>
            ) : (
              set.refused === "" && (
                <wa-button
                  size="s"
                  appearance="outlined"
                  loading={open.isPending && open.variables === i + 1}
                  disabled={open.isPending || dump.changed !== ""}
                  onClick={() => open.mutate(i + 1)}
                >
                  Open this one
                </wa-button>
              )
            )}
          </li>
        ))}
      </ul>
    </Part>
  );
}
