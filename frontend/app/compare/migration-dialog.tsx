import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { useMutation, useQuery } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { notify } from "~/components/toast";
import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import {
  type MigrationFile,
  MigrationGapKind,
  type SchemaSideSchema,
} from "~/gen/dbselect/v1/schema_compare_pb";
import { client } from "~/lib/api";
import { fileNameOf } from "~/lib/download";
import { own } from "~/lib/events";
import { countUsage } from "~/lib/reporting";
import { countOf } from "~/lib/text";
import { SavePath } from "~/tools/parts";
import { fileName } from "./files";
import { downOf } from "./migration";

/** Migrated is a compare whose checked differences are written as a migration. */
export interface Migrated {
  source: MessageInitShape<typeof SchemaSideSchema>;
  target: MessageInitShape<typeof SchemaSideSchema>;
  differenceIds: string[];
  /** schema is the target's schema, which the files are offered the name of. */
  schema: string;
}

/** useMigration is the Write migration dialog of a compare, and the way to open it. */
export function useMigration(migrated: Migrated): { write: () => void; dialog: ReactNode } {
  const [open, setOpen] = useState(false);
  const [round, setRound] = useState(0);
  const [writing, setWriting] = useState(false);
  // What the dialog writes is what was checked when it was opened.
  const [asked, setAsked] = useState(migrated);
  const close = () => setOpen(false);
  return {
    write: () => {
      setAsked(migrated);
      setRound((last) => last + 1);
      setOpen(true);
    },
    dialog: (
      <wa-dialog
        className="tool-dialog"
        label="Write migration"
        open={open}
        light-dismiss={!writing}
        onwa-hide={own((event) => {
          if (writing && open) {
            event.preventDefault();
          }
        })}
        onwa-after-hide={own(close)}
      >
        {round > 0 && (
          <Form key={round} migrated={asked} open={open} onWriting={setWriting} onClose={close} />
        )}
      </wa-dialog>
    ),
  };
}

function Form({
  migrated: { source, target, differenceIds, schema },
  open,
  onWriting,
  onClose,
}: {
  migrated: Migrated;
  open: boolean;
  onWriting: (writing: boolean) => void;
  onClose: () => void;
}) {
  const [up, setUp] = useState({ path: "", chosen: "" });
  // The down is named after the up until it is given a name of its own.
  const [ownDown, setOwnDown] = useState<{ path: string; chosen: string }>();
  const down = ownDown ?? { path: downOf(up.path), chosen: "" };
  const read = useQuery({
    queryKey: ["migration", source, target, differenceIds],
    queryFn: ({ signal }) =>
      client.writeSchemaMigration(
        { source, target, differenceIds, validateOnly: true },
        { signal },
      ),
    enabled: open,
    gcTime: 0,
    staleTime: Infinity,
  });
  const save = useMutation({
    mutationFn: () => {
      onWriting(true);
      return client.writeSchemaMigration({
        source,
        target,
        differenceIds,
        upPath: up.path.trim(),
        downPath: down.path.trim(),
        // Only a file the OS's own dialog asked about is replaced.
        overwriteUp: up.path === up.chosen,
        overwriteDown: down.path === down.chosen,
      });
    },
    onSuccess: (written) => {
      countUsage(Feature.EXPORTS);
      notify(
        `Wrote ${fileName(written.up?.path ?? "")} and ${fileName(written.down?.path ?? "")}. Nothing was run.`,
      );
      onClose();
    },
    onSettled: () => onWriting(false),
  });
  const named = fileNameOf(schema, "schema");
  const ready = read.data !== undefined && up.path.trim() !== "" && down.path.trim() !== "";
  return (
    <>
      <form className="tool-form" onSubmit={(e) => e.preventDefault()}>
        <p className="form-note">
          Two SQL files: the up makes the {countOf(differenceIds.length, "checked change")}, and the
          down takes {differenceIds.length === 1 ? "it" : "them"} back. dbSelect writes both and
          runs neither.
        </p>
        {read.error ? (
          <ErrorCallout
            title="The migration cannot be written"
            error={read.error}
            onRetry={() => void read.refetch()}
            retrying={read.isFetching}
          />
        ) : read.data ? (
          <>
            <Written
              name="Up"
              file={read.data.up}
              none="It makes every difference of the two schemas."
            />
            <Written
              name="Down"
              file={read.data.down}
              none="It takes everything the up does back, and the up removes no rows."
            />
          </>
        ) : (
          <Busy>Writing both files' statements…</Busy>
        )}
        <SavePath
          label="Up file"
          kind="migration"
          named={`${named}.up.sql`}
          extension=".sql"
          value={up.path}
          first
          onChange={(change) => {
            setUp((now) => ({ ...now, ...change }));
            save.reset();
          }}
        />
        <SavePath
          label="Down file"
          kind="migration"
          named={up.path === "" ? `${named}.down.sql` : fileName(down.path)}
          extension=".sql"
          value={down.path}
          hint="Named after the up file until you name it."
          onChange={(change) => {
            setOwnDown((now) => ({ chosen: "", ...now, ...change }));
            save.reset();
          }}
        />
        {save.error && <ErrorCallout title="The migration was not written" error={save.error} />}
      </form>
      <wa-button slot="footer" appearance="plain" disabled={save.isPending} onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        disabled={!ready}
        loading={save.isPending}
        onClick={() => save.mutate()}
      >
        Write both files
      </wa-button>
    </>
  );
}

const kinds: Record<MigrationGapKind, { word: string; tone: string }> = {
  [MigrationGapKind.UNSPECIFIED]: { word: "note", tone: "" },
  [MigrationGapKind.LOST]: { word: "loses data", tone: "chip-danger" },
  [MigrationGapKind.NOT_RESTORED]: { word: "not restored", tone: "chip-danger" },
  [MigrationGapKind.REFUSED]: { word: "may be refused", tone: "chip-warning" },
  [MigrationGapKind.NOT_KEPT]: { word: "not kept", tone: "chip-warning" },
  [MigrationGapKind.BY_HAND]: { word: "by hand", tone: "" },
  [MigrationGapKind.NOT_CHOSEN]: { word: "not checked", tone: "" },
};

/** Written is one of the two files before it is saved: how much it runs, and each thing it says it cannot do. */
function Written({
  name,
  file,
  none,
}: {
  name: string;
  file: MigrationFile | undefined;
  /** none is said of a file that leaves nothing out. */
  none: string;
}) {
  if (!file) {
    return null;
  }
  return (
    <section className="migration-file" aria-label={name}>
      <div className="wa-cluster wa-gap-xs">
        <span className="eyebrow">{name}</span>
        <span className="chip">{countOf(file.statements, "statement")}</span>
      </div>
      {file.gaps.length === 0 ? (
        <p className="form-note">{none}</p>
      ) : (
        <ul
          className="file-columns migration-gaps"
          aria-label={`What the ${name.toLowerCase()} file does not do`}
          tabIndex={0}
        >
          {file.gaps.map((gap, i) => (
            <li key={i}>
              <span className={`chip ${kinds[gap.kind].tone}`.trim()}>{kinds[gap.kind].word}</span>{" "}
              {gap.text}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
