/**
 * FileKind is what a file picked is for, which names the OS file dialog and the files it shows first: a database
 * that is a file, an Access database, a client certificate and its key, a dump to restore, a database's own tool, a schema as DBML, a schema's snapshot.
 */
export type FileKind =
  | "database"
  | "access"
  | "certificate"
  | "key"
  | "backup-certificate"
  | "backup-key"
  | "dump"
  | "dump-to-open"
  | "tool"
  | "dbml"
  | "snapshot";

/**
 * SaveKind is what a file saved is, which titles the OS save dialog: a dump, a statement's rows exported, a
 * schema's snapshot, or one of a migration's two files.
 */
export type SaveKind = "dump" | "export" | "snapshot" | "migration";

/** Extension is a saved file's, with the dot the shell asks for: without one its dialog shows every file. */
export type Extension = `.${string}`;

/** DesktopBridge is what the desktop shell's preload script adds to the page. A browser has none of it. */
interface DesktopBridge {
  /** pickFile shows the OS file dialog for a kind of file and resolves to its path, or to null when dismissed. */
  pickFile(kind: FileKind): Promise<string | null>;
  /**
   * pickSaveFile shows the OS save dialog, which asks before a file is replaced, under a name to start from and
   * showing the files of an extension, and resolves to the path chosen, or to null when dismissed.
   */
  pickSaveFile(kind: SaveKind, defaultName: string, extension: string): Promise<string | null>;
  /** pickDataFiles shows the OS file dialog for data files, several at once, and resolves to their paths. */
  pickDataFiles(): Promise<string[]>;
  /** onOpenFiles calls back with the files the system asked the app to open: its Open with, or a second start. */
  onOpenFiles(open: (paths: string[]) => void): void;
  /** pickFolder shows the OS folder dialog and resolves to the folder's path, or to null when dismissed. */
  pickFolder(): Promise<string | null>;
  /** pathOf is where a file the page was given, chosen or dropped, is on this machine, or "" where it is on none. */
  pathOf(file: File): string;
  /**
   * aiWritesWait says how many writes of AI clients wait to be approved, and which is the newest and for which
   * connection, for the shell to tell of while its window is behind others.
   */
  aiWritesWait(count: number, id: string, connection: string): void;
  /** onReviewAiWrites runs review with a request's id when the customer clicks what the shell told of it. */
  onReviewAiWrites(review: (id: string) => void): () => void;
}

declare global {
  interface Window {
    dbselectDesktop?: DesktopBridge;
  }
}

export function desktop(): DesktopBridge | undefined {
  return window.dbselectDesktop;
}
