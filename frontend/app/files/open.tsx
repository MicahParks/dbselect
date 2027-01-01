import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import { faFileZipper } from "@fortawesome/sharp-solid-svg-icons/faFileZipper";
import { faFolderOpen } from "@fortawesome/sharp-solid-svg-icons/faFolderOpen";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { create } from "@bufbuild/protobuf";
import { useMutation } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { useLocation, useNavigate, useRevalidator } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { type Command, useCommands } from "~/components/palette";
import { isAccessPath } from "~/access/model";
import { openAccess } from "~/access/open";
import { CertificateDialog } from "~/backup/certificate-dialog";
import { openDumpFile, openDumps } from "~/dump/open";
import { type Connection, Engine } from "~/gen/dbselect/v1/connection_pb";
import { type DataFile, DataFileSchema, type UnopenedFile } from "~/gen/dbselect/v1/files_pb";
import { client, errorMessage, queryClient } from "~/lib/api";
import { desktop } from "~/lib/desktop";
import { own, typed } from "~/lib/events";
import { listenerSet } from "~/lib/listeners";
import {
  catalogQuery,
  invalidateCatalog,
  refreshSession,
  rememberConnection,
  useSession,
} from "~/lib/session";
import { countOf } from "~/lib/text";
import { dumpHref } from "~/workspace/store";
import { FilePassword } from "./file-password";
import { isWholeFile } from "./kinds";
import { fileName, isDataFiles, openFileQuery } from "./model";
import { connect, unlocking } from "./unlock";

const asked = listenerSet();

/** Purpose is what one file is asked for, where it is not to be opened beside others. */
interface Purpose {
  label: string;
  action: string;
  run: (path: string) => Promise<void>;
  /** example is a path as one is typed. */
  example?: string;
}

let wanted: Purpose | null = null;

/** pickFile asks for one data file as openFiles does, and hands on its path. */
export function pickFile(purpose: Purpose) {
  wanted = purpose;
  asked.notify();
}

let given: string[] | null = null;

/** openPaths opens files by their paths, from any screen, as a drop of them does. */
export function openPaths(paths: string[]) {
  given = paths;
  asked.notify();
}

const left = listenerSet();
let leftOut: UnopenedFile[] = [];

/** sayUnopened tells which files of a connection were left out as it opened, and why. */
export function sayUnopened(files: UnopenedFile[]) {
  if (files.length > 0) {
    leftOut = files;
    left.notify();
  }
}

/** openFiles asks for data files, from any screen: the OS's dialog in the desktop app, else a dialog for paths. */
export function openFiles() {
  asked.notify();
}

/**
 * useSetFiles changes the files a connection has open and has everything that shows them read again. The connection,
 * its tabs, and the files that stay are as they were.
 */
export function useSetFiles() {
  const revalidator = useRevalidator();
  return async (
    connection: Connection,
    files: Pick<DataFile, "path" | "csv" | "json" | "workbook" | "dbf" | "added">[],
  ) => {
    const response = await unlocking((filePasswords) =>
      client.setOpenFiles({ connectionId: connection.id, files, filePasswords }),
    );
    await refreshSession();
    await Promise.all([
      revalidator.revalidate(),
      invalidateCatalog(connection.id),
      queryClient.invalidateQueries({ queryKey: ["openFile", connection.id] }),
    ]);
    return response;
  };
}

/** MOST_ASKED is how many of a workbook's sheets are asked whether they were shown last. */
const MOST_ASKED = 100;

/** firstTable is the table of the first of paths, or of the connection's first file. */
async function firstTable(connectionId: string, path?: string) {
  const { schemas } = await queryClient.fetchQuery(catalogQuery(connectionId, false));
  const schema = schemas[0];
  const tables = schema?.relations ?? [];
  const from = path ?? tables[0]?.comment;
  const sheets = tables.filter((r) => r.comment === from).slice(0, MOST_ASKED);
  let table = sheets[0] ?? tables[0];
  if (sheets.length > 1) {
    // A workbook opens at the sheet that Excel showed last.
    const files = await Promise.all(
      sheets.map((s) => queryClient.fetchQuery(openFileQuery(connectionId, s.name))),
    );
    table = sheets[files.findIndex((f) => f?.sheetFacts?.active)] ?? table;
  }
  return schema && table
    ? `/c/${connectionId}/t/${encodeURIComponent(schema.name)}/${encodeURIComponent(table.name)}`
    : `/c/${connectionId}`;
}

/**
 * FileOpener is how data files are opened from any screen: the Open files dialog, Ctrl+O, a drop on the window,
 * and the system's Open with. A workspace of files takes more into it, and anywhere else they open together as a
 * connection of their own. A database dump among them always opens by itself. What could not be opened is always said.
 */
export function FileOpener() {
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const session = useSession();
  const setFiles = useSetFiles();
  const [typing, setTyping] = useState(false);
  const [purpose, setPurpose] = useState<Purpose | null>(null);
  const [paths, setPaths] = useState("");
  const [unopened, setUnopened] = useState<UnopenedFile[]>([]);
  const here = session.data?.connections.find(
    (c) => pathname === `/c/${c.id}` || pathname.startsWith(`/c/${c.id}/`),
  );
  const into = here && isDataFiles(here) ? here : undefined;

  const openRest = async (paths: string[]) => {
    const files = paths.map((path) => create(DataFileSchema, { path }));
    if (into) {
      const response = await setFiles(into, [...(into.files?.files ?? []), ...files]);
      const added = response.connection?.files?.files[into.files?.files.length ?? 0];
      const path = added?.path ?? paths[0];
      await navigate(await firstTable(into.id, path), { viewTransition: true });
      return response.unopenedFiles;
    }
    const response = await connect({
      source: {
        case: "fields",
        value: { engine: Engine.FILES, target: { case: "files", value: { files } } },
      },
    });
    await refreshSession();
    if (response.connection) {
      rememberConnection(response.connection.id);
      await navigate(await firstTable(response.connection.id), { viewTransition: true });
    }
    return response.unopenedFiles;
  };

  const openOthers = async (paths: string[]) => {
    const dumps = (await client.findDumps({ paths })).paths;
    if (dumps.length === 0) {
      return openRest(paths);
    }
    const { opened, refused } = await openDumps(dumps);
    if (opened) {
      await navigate(dumpHref(opened.id), { viewTransition: true });
    }
    const rest = paths.filter((path) => !dumps.includes(path));
    if (rest.length === 0) {
      return refused;
    }
    const left = await openRest(rest).catch((err: unknown) =>
      rest.map((path) => ({ path, reason: errorMessage(err) }) as UnopenedFile),
    );
    return [...refused, ...left];
  };

  const open = useMutation({
    mutationFn: async ({ paths, purpose }: { paths: string[]; purpose?: Purpose | null }) => {
      if (purpose) {
        await purpose.run(paths[0]!);
        return [];
      }
      const databases = paths.filter(isAccessPath);
      if (databases.length > 0) {
        const { opened, refused } = await openAccess(databases);
        if (opened) {
          await navigate(`/c/${opened.id}`, { viewTransition: true });
        }
        const others = paths.filter((path) => !databases.includes(path));
        if (others.length === 0) {
          return refused;
        }
        const left = await openOthers(others).catch((err: unknown) =>
          others.map((path) => ({ path, reason: errorMessage(err) }) as UnopenedFile),
        );
        return [...refused, ...left];
      }
      return openOthers(paths);
    },
    onSuccess: (left) => {
      setTyping(false);
      setPaths("");
      setUnopened(left);
    },
  });
  const { mutate, reset } = open;

  const ask = async () => {
    reset();
    const purpose = wanted;
    wanted = null;
    setPurpose(purpose);
    const pick = desktop()?.pickDataFiles;
    if (!pick) {
      setTyping(true);
      return;
    }
    const chosen = await pick();
    if (chosen.length > 0) {
      mutate({ paths: chosen, purpose });
    }
  };
  const askFolder = async (purpose: Purpose | null = null) => {
    const pick = desktop()?.pickFolder;
    if (!pick) {
      wanted = purpose;
      return ask();
    }
    const folder = await pick();
    if (folder) {
      reset();
      mutate({ paths: [folder], purpose });
    }
  };
  // What the listeners below call, which outlive the render that made them.
  const now = useRef({ ask, mutate });
  now.current = { ask, mutate };

  useEffect(
    () =>
      asked.subscribe(() => {
        const paths = given;
        given = null;
        if (paths) {
          now.current.mutate({ paths });
        } else {
          void now.current.ask();
        }
      }),
    [],
  );
  useEffect(() => left.subscribe(() => setUnopened(leftOut)), []);
  useEffect(() => desktop()?.onOpenFiles?.((files) => now.current.mutate({ paths: files })), []);
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (
        event.key.toLowerCase() === "o" &&
        (event.ctrlKey || event.metaKey) &&
        !event.shiftKey &&
        !event.altKey
      ) {
        event.preventDefault();
        void now.current.ask();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  useCommands((): Command[] => [
    {
      id: "open-files",
      group: "Connections",
      label: "Open files…",
      detail: "Ctrl+O",
      icon: faFolderOpen,
      keywords:
        "access mdb accdb csv tsv text file open drop excel xlsx xls xlsb ods libreoffice opendocument workbook sheet json ndjson jsonl dbf dbase foxpro shapefile",
      run: () => void ask(),
    },
    {
      id: "open-folder",
      group: "Connections",
      label: "Open a folder…",
      detail: "every data file directly in it, or pg_dump's folder",
      icon: faFolderOpen,
      keywords: "files csv excel json dbf directory",
      run: () => void askFolder(),
    },
    {
      id: "open-dump",
      group: "Connections",
      label: "Open a dump or a backup…",
      detail: "pg_dump, mysqldump, or a SQL Server .bak",
      icon: faFileZipper,
      keywords: "database pg_dump mysqldump mariadb backup sql dmp bak mssql restore",
      run: () => pickFile(dumpPurpose),
    },
    {
      id: "open-dump-folder",
      group: "Connections",
      label: "Open a dump folder…",
      detail: "pg_dump -Fd",
      icon: faFolderOpen,
      keywords: "pg_dump directory parallel jobs toc.dat backup restore",
      run: () => void askFolder({ ...dumpPurpose, example: "~/backups/shop" }),
    },
  ]);
  const dumpPurpose: Purpose = {
    label: "Open a dump or a backup",
    action: "Open",
    example: "~/backups/shop.sql.gz",
    run: async (path) => navigate(await openDumpFile(path), { viewTransition: true }),
  };

  const typedPaths = paths
    .split("\n")
    .map((p) => p.trim())
    .filter((p) => p !== "");
  const closed = () => {
    setTyping(false);
    reset();
  };
  // A drop or the OS's dialog has no dialog of the app's that its failure could be said in.
  const failed = open.isError && !typing;
  return (
    <>
      <CertificateDialog />
      <FilePassword />
      <DropVeil
        into={here}
        onFiles={(files) => {
          reset();
          mutate({ paths: files });
        }}
      />
      <wa-dialog
        label={purpose?.label ?? "Open files"}
        open={typing}
        onwa-after-hide={own(closed)}
        style={{ "--width": "36rem" }}
      >
        <form
          className="wa-stack wa-gap-m"
          onSubmit={(event) => {
            event.preventDefault();
            if (typedPaths.length > 0 && !open.isPending) {
              mutate({ paths: typedPaths, purpose });
            }
          }}
        >
          <wa-textarea
            autofocus
            className="mono-value"
            label={purpose ? "Path" : "Paths"}
            placeholder={
              purpose
                ? (purpose.example ?? "~/data/orders.csv")
                : "~/data/orders.csv\n~/data/customers.xlsx"
            }
            rows={purpose ? 1 : 4}
            resize="auto"
            spellcheck={false}
            value={paths}
            onInput={(e) => setPaths(typed(e))}
          >
            <span slot="hint">
              {purpose
                ? "A database's dump, pg_dump's folder, or a SQL Server backup, on the machine dbSelect runs on. It is opened read-only: dbSelect never writes to it."
                : "One path a line, on the machine dbSelect runs on. A folder opens the data files directly in it, or the dump it is. Each file is a table, and each sheet of a workbook, opened read-only: dbSelect never writes to it."}
            </span>
          </wa-textarea>
          {open.isError && <ErrorCallout title="Nothing was opened" error={open.error} />}
        </form>
        <wa-button slot="footer" appearance="plain" onClick={() => setTyping(false)}>
          Cancel
        </wa-button>
        <wa-button
          slot="footer"
          variant="brand"
          className="cta"
          disabled={typedPaths.length === 0}
          loading={open.isPending}
          onClick={() => mutate({ paths: typedPaths, purpose })}
        >
          {purpose?.action ?? "Open"}
        </wa-button>
      </wa-dialog>
      <wa-dialog
        label={
          failed ? "The files were not opened" : `${countOf(unopened.length, "file")} not opened`
        }
        open={failed || unopened.length > 0}
        onwa-after-hide={own(() => {
          setUnopened([]);
          reset();
        })}
      >
        {failed ? (
          <ErrorCallout title="Nothing was opened" error={open.error} />
        ) : (
          <ul className="unopened">
            {unopened.map((file) => (
              <li key={file.path}>
                <strong className="mono" title={file.path}>
                  {fileName(file.path)}
                </strong>
                <span>{file.reason}</span>
              </li>
            ))}
          </ul>
        )}
        <wa-button slot="footer" variant="brand" data-dialog="close">
          Close
        </wa-button>
      </wa-dialog>
    </>
  );
}

/**
 * A drag that has said nothing for this long has left the window: no event says so reliably. One held still speaks
 * every 350 ms, give or take 200.
 */
const LEFT_MS = 700;

/**
 * DropVeil lies over the window while a file is dragged over it, and takes the drop. Only the desktop app knows
 * where a dropped file is, so a browser has none. A dialog that takes a file keeps its own drop.
 */
function DropVeil({
  into,
  onFiles,
}: {
  into: Connection | undefined;
  onFiles: (paths: string[]) => void;
}) {
  const [over, setOver] = useState(false);
  const take = useRef(onFiles);
  take.current = onFiles;
  useEffect(() => {
    const pathOf = desktop()?.pathOf;
    if (!pathOf) {
      return;
    }
    let timer = 0;
    const ours = (event: DragEvent) =>
      event.dataTransfer?.types.includes("Files") &&
      document.querySelector("wa-dialog[open] wa-file-input") === null;
    const onOver = (event: DragEvent) => {
      if (!ours(event)) {
        return;
      }
      event.preventDefault();
      setOver(true);
      window.clearTimeout(timer);
      timer = window.setTimeout(() => setOver(false), LEFT_MS);
    };
    const onDrop = (event: DragEvent) => {
      if (!ours(event)) {
        return;
      }
      event.preventDefault();
      window.clearTimeout(timer);
      setOver(false);
      const paths = [...(event.dataTransfer?.files ?? [])].map(pathOf).filter((p) => p !== "");
      if (paths.length > 0) {
        take.current(paths);
      }
    };
    // Over an element new to it a drag only enters, and what does not take that is refused the drop.
    window.addEventListener("dragenter", onOver);
    window.addEventListener("dragover", onOver);
    window.addEventListener("drop", onDrop);
    return () => {
      window.clearTimeout(timer);
      window.removeEventListener("dragenter", onOver);
      window.removeEventListener("dragover", onOver);
      window.removeEventListener("drop", onDrop);
    };
  }, []);
  if (!over) {
    return null;
  }
  const adds = into !== undefined && isDataFiles(into);
  return (
    <div className="drop-veil" aria-hidden="true">
      <div className="drop-veil-frame">
        <FontAwesomeIcon icon={faFolderOpen} />
        <strong>{adds ? "Drop to add to these files" : "Drop to open"}</strong>
        <p>
          CSV, Excel, OpenDocument, JSON, and dBASE files open read-only. dbSelect never writes to
          them.
        </p>
        <p>
          A database dump, a SQL Server backup, or a Microsoft Access database opens by itself,
          read-only. Nothing in it runs.
        </p>
        {into && !adds && !isWholeFile(into) && (
          <p>It opens as a table of its own. To load it into a table, use Import.</p>
        )}
      </div>
    </div>
  );
}
