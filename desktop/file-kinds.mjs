// Each file the page may ask for, by the kind it names: the dialog's title and the files it shows first.
export const fileKinds = {
  database: {
    title: "Open a database file",
    filter: { name: "SQLite databases", extensions: ["db", "sqlite", "sqlite3", "db3"] },
  },
  access: {
    title: "Open an Access database",
    filter: {
      name: "Microsoft Access databases",
      extensions: ["accdb", "mdb", "accde", "mde", "accdt", "accdr"],
    },
  },
  certificate: {
    title: "Choose the client certificate",
    filter: { name: "PEM certificates", extensions: ["pem", "crt", "cer"] },
  },
  key: {
    title: "Choose the client key",
    filter: { name: "PEM keys", extensions: ["pem", "key"] },
  },
  // What opens an encrypted SQL Server backup, as BACKUP CERTIFICATE writes it.
  "backup-certificate": {
    title: "Choose the backup's certificate",
    filter: { name: "Certificates", extensions: ["cer", "crt", "der"] },
  },
  "backup-key": {
    title: "Choose the certificate's private key",
    filter: { name: "Private keys", extensions: ["pvk", "key"] },
  },
  // A dump to restore, whichever database's tool wrote it.
  dump: {
    title: "Choose the dump to restore",
    filter: {
      name: "Database dumps",
      extensions: ["dump", "sql", "bacpac", "archive", "fbk", "dmp", "gz"],
    },
  },
  "dump-to-open": {
    title: "Choose the dump or the backup",
    filter: {
      name: "Database dumps and backups",
      extensions: [
        "sql",
        "dump",
        "backup",
        "bak",
        "dmp",
        "gz",
        "zst",
        "lz4",
        "bz2",
        "xz",
        "tar",
        "dat",
      ],
    },
  },
  // Data files, and what opens by itself: a database's dump or backup, and an Access database.
  data: {
    title: "Open files",
    filter: {
      name: "Data files, dumps, backups, and Access databases",
      extensions: [
        "csv",
        "tsv",
        "tab",
        "psv",
        "txt",
        "xlsx",
        "xlsm",
        "xlsb",
        "xls",
        "ods",
        "json",
        "jsonl",
        "ndjson",
        "geojson",
        "dbf",
        "accdb",
        "mdb",
        "sql",
        "dump",
        "gz",
        "zst",
        "lz4",
        "bz2",
        "xz",
        "backup",
        "bak",
        "dmp",
        "tar",
        "dat",
      ],
    },
  },
  dbml: {
    title: "Choose the DBML file",
    filter: { name: "DBML files", extensions: ["dbml"] },
  },
  snapshot: {
    title: "Choose the schema snapshot",
    filter: { name: "Schema snapshots", extensions: ["json"] },
  },
  // A database's own tool, which Windows knows by its extension and the others by nothing.
  tool: {
    title: "Choose the database tool",
    filter: {
      name: "Programs",
      extensions: process.platform === "win32" ? ["exe", "cmd", "bat"] : ["*"],
    },
  },
};

// Each file the page may ask to save, by the kind it names: the dialog's title, and what its files are called.
export const saveKinds = {
  dump: { title: "Save the dump as", files: "Database dumps" },
  export: { title: "Export the rows to", files: "Exported rows" },
  snapshot: { title: "Save the schema snapshot as", files: "Schema snapshots" },
  migration: { title: "Save the migration as", files: "SQL files" },
};
