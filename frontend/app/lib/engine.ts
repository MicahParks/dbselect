import { ConstraintKind } from "~/gen/dbselect/v1/catalog_pb";
import {
  Capability,
  type Connection,
  Engine,
  type EngineTraits,
  Support,
} from "~/gen/dbselect/v1/connection_pb";

interface EngineText {
  /** name is what a connection to the engine is called. */
  name: string;
  /** choice is the engine's entry in the connect screen's picker. */
  choice: string;
  /** database labels a server's database field: Oracle's names a service. Empty is an engine with none. */
  database: string;
  databasePlaceholder?: string;
  databaseHint?: string;
  /** usernamePlaceholder and usernameHint are where a user and password sign in: Redis's ACL user is optional. */
  usernamePlaceholder?: string;
  usernameHint?: string;
  tlsLabel: string;
  tlsDefault: string;
  urlExample: string;
  urlHint: string;
  /** types are the engine's common column types, offered beside a type that is typed. */
  types: readonly string[];
  /** idType is the type of a new table's first column: a number the database counts up. */
  idType: string;
  /** keys is an engine whose tables declare a primary key; one without makes a table of columns alone. */
  keys: boolean;
  /** notNull is false where a new table's columns take no NOT NULL, so its first column takes NULL. */
  notNull?: boolean;
  /** documents is an engine whose rows are documents, which may lack a field: an edit can unset one. */
  documents?: boolean;
  /**
   * extendedJSON is an engine of MongoDB's commands, not SQL: a filter document in place of a WHERE clause, a row
   * copied and exported as Extended JSON, and no SQL literal or INSERT.
   */
  extendedJSON?: boolean;
  /**
   * sql is false where the engine's language is not SQL, MongoDB's and Redis's commands: nothing offers its rows or
   * values as SQL, and its query tab has no Format.
   */
  sql?: boolean;
  /** inserts is false where the engine's SQL has no INSERT, and only reads: nothing offers its rows as one. */
  inserts?: boolean;
  /** keyPattern is an engine whose rows' condition is a key pattern, as SCAN MATCH takes it, not a WHERE clause. */
  keyPattern?: boolean;
  /** loginScript says what the read-only login dialog writes, where that is not SQL. */
  loginScript?: string;
  /** dumpDirectory names the directory on the server a dump's file stays in, where the engine's tool keeps it there. */
  dumpDirectory?: string;
}

/** redisText is Redis's words, and Valkey's, which speaks Redis's protocol under URLs of its own scheme. */
function redisText(name: string, scheme: string): EngineText {
  return {
    name,
    choice: name,
    database: "Database number",
    databasePlaceholder: "0",
    databaseHint: "A logical database, 0 to 15 by default.",
    usernamePlaceholder: "default",
    usernameHint: "An ACL user. Empty signs in as the default user.",
    tlsLabel: "TLS",
    tlsDefault: "disable",
    urlExample: `${scheme}://user:password@localhost:6379/0`,
    urlHint: `A ${scheme}:// URL, or ${scheme}s:// over TLS, the database's number after the slash; it takes no query.`,
    types: [],
    idType: "",
    keys: false,
    sql: false,
    keyPattern: true,
    loginScript:
      "dbSelect writes the ACL SETUSER command that makes an ACL user able to read every key and write none, and opens it in a query tab. Read it, and run it as a user that may change ACL users.",
  };
}

const text: Record<Engine, EngineText> = {
  [Engine.UNSPECIFIED]: {
    name: "",
    choice: "",
    database: "",
    tlsLabel: "",
    tlsDefault: "",
    urlExample: "",
    urlHint: "",
    types: [],
    idType: "",
    keys: false,
  },
  [Engine.POSTGRESQL]: {
    name: "PostgreSQL",
    choice: "PostgreSQL",
    database: "Database",
    tlsLabel: "SSL mode",
    tlsDefault: "prefer",
    urlExample: "postgres://user:password@localhost:5432/database",
    urlHint: "A libpq URL or keyword/value string; sslmode and other options go in the URL.",
    types: [
      "integer",
      "bigint",
      "numeric(10,2)",
      "text",
      "varchar(255)",
      "boolean",
      "date",
      "timestamptz",
      "uuid",
      "jsonb",
    ],
    idType: "integer GENERATED ALWAYS AS IDENTITY",
    keys: true,
  },
  [Engine.MYSQL]: {
    name: "MySQL",
    choice: "MySQL or MariaDB",
    database: "Database",
    tlsLabel: "TLS mode",
    tlsDefault: "preferred",
    urlExample: "mysql://user:password@localhost:3306/database",
    urlHint: "A mysql:// or mariadb:// URL; ?tls= takes a TLS mode.",
    types: [
      "int",
      "bigint",
      "decimal(10,2)",
      "varchar(255)",
      "text",
      "tinyint(1)",
      "date",
      "datetime",
      "json",
    ],
    idType: "int AUTO_INCREMENT",
    keys: true,
  },
  [Engine.MARIADB]: {
    name: "MariaDB",
    choice: "MariaDB",
    database: "Database",
    tlsLabel: "TLS mode",
    tlsDefault: "preferred",
    urlExample: "mariadb://user:password@localhost:3306/database",
    urlHint: "A mysql:// or mariadb:// URL; ?tls= takes a TLS mode.",
    types: [
      "int",
      "bigint",
      "decimal(10,2)",
      "varchar(255)",
      "text",
      "tinyint(1)",
      "date",
      "datetime",
      "json",
    ],
    idType: "int AUTO_INCREMENT",
    keys: true,
  },
  [Engine.SQLITE]: {
    name: "SQLite",
    choice: "SQLite",
    database: "",
    tlsLabel: "",
    tlsDefault: "",
    urlExample: "",
    urlHint: "",
    types: ["INTEGER", "REAL", "TEXT", "BLOB", "NUMERIC"],
    idType: "INTEGER",
    keys: true,
  },
  [Engine.SQLSERVER]: {
    name: "SQL Server",
    choice: "SQL Server",
    database: "Database",
    tlsLabel: "Encryption",
    tlsDefault: "optional",
    urlExample: "sqlserver://user:password@localhost:1433?database=name",
    urlHint: "A sqlserver:// URL; encrypt and trustservercertificate go in it.",
    types: [
      "int",
      "bigint",
      "decimal(10,2)",
      "nvarchar(255)",
      "nvarchar(max)",
      "bit",
      "date",
      "datetime2",
      "uniqueidentifier",
    ],
    idType: "int IDENTITY(1,1)",
    keys: true,
  },
  [Engine.ORACLE]: {
    name: "Oracle",
    choice: "Oracle",
    database: "Service name",
    tlsLabel: "TLS",
    tlsDefault: "disable",
    urlExample: "oracle://user:password@localhost:1521/FREEPDB1",
    urlHint: "An oracle:// URL, the service after the slash; SID, SSL, and WALLET go in its query.",
    types: [
      "NUMBER",
      "NUMBER(10,2)",
      "VARCHAR2(255)",
      "CLOB",
      "DATE",
      "TIMESTAMP",
      "RAW(16)",
      "BLOB",
      "JSON",
    ],
    idType: "NUMBER GENERATED BY DEFAULT AS IDENTITY",
    keys: true,
    dumpDirectory: "DATA_PUMP_DIR",
  },
  [Engine.CLICKHOUSE]: {
    name: "ClickHouse",
    choice: "ClickHouse",
    database: "Database",
    tlsLabel: "TLS",
    tlsDefault: "disable",
    urlExample: "clickhouse://user:password@localhost:9000/default",
    urlHint:
      "A clickhouse:// URL; protocol=http reaches its HTTP interface, and secure=true and skip_verify=true go in its query.",
    types: [
      "UInt64",
      "Int32",
      "Float64",
      "Decimal(10, 2)",
      "String",
      "LowCardinality(String)",
      "Date",
      "DateTime64(3)",
      "UUID",
      "Array(String)",
    ],
    idType: "UInt64",
    keys: true,
  },
  [Engine.TRINO]: {
    name: "Trino",
    choice: "Trino",
    database: "Catalog",
    tlsLabel: "TLS",
    tlsDefault: "disable",
    urlExample: "trino://user@localhost:8080/catalog/schema",
    urlHint:
      "A trino:// URL, the catalog and schema after the slash; SSL=true is HTTPS, and accessToken and the driver's other settings go in its query.",
    types: [
      "bigint",
      "integer",
      "double",
      "decimal(10,2)",
      "varchar",
      "boolean",
      "date",
      "timestamp(3)",
      "timestamp(3) with time zone",
      "uuid",
      "array(varchar)",
    ],
    idType: "bigint",
    keys: false,
  },
  [Engine.FIREBIRD]: {
    name: "Firebird",
    choice: "Firebird",
    database: "Database path or alias",
    tlsLabel: "Wire encryption",
    tlsDefault: "enabled",
    urlExample: "firebird://user:password@localhost:3050/var/lib/firebird/data/employee.fdb",
    urlHint:
      "A firebird:// URL, the database's path or alias after the slash; wire_crypt and role go in its query.",
    types: [
      "INTEGER",
      "BIGINT",
      "NUMERIC(10,2)",
      "VARCHAR(255)",
      "BLOB SUB_TYPE TEXT",
      "BOOLEAN",
      "DATE",
      "TIMESTAMP",
      "CHAR(16) CHARACTER SET OCTETS",
    ],
    idType: "INTEGER GENERATED BY DEFAULT AS IDENTITY",
    keys: true,
  },
  [Engine.COCKROACHDB]: {
    name: "CockroachDB",
    choice: "CockroachDB",
    database: "Database",
    tlsLabel: "SSL mode",
    tlsDefault: "prefer",
    urlExample: "cockroachdb://user:password@localhost:26257/defaultdb",
    urlHint:
      "A cockroachdb:// or postgresql:// URL in libpq's terms; sslmode and other options go in the URL.",
    types: [
      "INT8",
      "DECIMAL(10,2)",
      "STRING",
      "BOOL",
      "DATE",
      "TIMESTAMPTZ",
      "UUID",
      "JSONB",
      "STRING[]",
    ],
    idType: "INT8 GENERATED ALWAYS AS IDENTITY",
    keys: true,
  },
  [Engine.DYNAMODB]: {
    name: "DynamoDB",
    choice: "DynamoDB",
    database: "Region",
    tlsLabel: "TLS",
    tlsDefault: "verify",
    urlExample: "dynamodb://AKIA…:secret@?region=us-east-1",
    urlHint:
      "A dynamodb:// URL, an access key before the @ and an endpoint's host after it, empty for AWS's own; region, profile, sessionToken, and tls=disable go in its query.",
    types: [],
    idType: "",
    keys: true,
    documents: true,
  },
  [Engine.MONGODB]: {
    name: "MongoDB",
    choice: "MongoDB",
    database: "Database",
    tlsLabel: "TLS",
    tlsDefault: "disable",
    urlExample: "mongodb://user:password@localhost:27017/database?authSource=admin",
    urlHint:
      "A mongodb:// or mongodb+srv:// URL; authSource, replicaSet, tls, and the driver's other options go in its query.",
    types: [],
    idType: "",
    keys: false,
    documents: true,
    extendedJSON: true,
    sql: false,
  },
  [Engine.REDIS]: redisText("Redis", "redis"),
  [Engine.VALKEY]: redisText("Valkey", "valkey"),
  [Engine.ELASTICSEARCH]: {
    name: "Elasticsearch",
    choice: "Elasticsearch",
    database: "",
    tlsLabel: "TLS",
    tlsDefault: "disable",
    urlExample: "https://elastic:password@localhost:9200",
    urlHint:
      "An http:// or https:// URL, as the cluster's own clients take; elasticsearch://…?tls=require skips checking the certificate, and api_key= signs in by an API key.",
    types: [],
    idType: "",
    keys: false,
    inserts: false,
  },
  [Engine.OPENSEARCH]: {
    name: "OpenSearch",
    choice: "OpenSearch",
    database: "",
    tlsLabel: "TLS",
    tlsDefault: "disable",
    urlExample: "https://admin:password@localhost:9200",
    urlHint:
      "An http:// or https:// URL, as the cluster's own clients take; opensearch://…?tls=require skips checking the certificate, and api_key= signs in by an API key.",
    types: [],
    idType: "",
    keys: false,
    inserts: false,
  },
  [Engine.FILES]: {
    name: "Data files",
    choice: "Data files",
    database: "",
    tlsLabel: "",
    tlsDefault: "",
    urlExample: "",
    urlHint: "",
    types: [],
    idType: "",
    keys: false,
  },
  [Engine.ACCESS]: {
    name: "Microsoft Access",
    choice: "Access",
    database: "",
    tlsLabel: "",
    tlsDefault: "",
    urlExample: "",
    urlHint: "",
    types: [],
    idType: "",
    keys: false,
  },
  [Engine.ACROSS]: {
    name: "Across connections",
    choice: "",
    database: "",
    tlsLabel: "",
    tlsDefault: "",
    urlExample: "",
    urlHint: "",
    types: [],
    idType: "",
    keys: false,
  },
};

// marks are each engine's two letters, drawn in a block where a connection is named. A connection to files has those
// of the kind of file it is (files/letters.ts), and these where its files are of several.
const marks: Record<Engine, string> = {
  [Engine.UNSPECIFIED]: "DB",
  [Engine.POSTGRESQL]: "PG",
  [Engine.MYSQL]: "MY",
  [Engine.MARIADB]: "MA",
  [Engine.SQLITE]: "SL",
  [Engine.SQLSERVER]: "MS",
  [Engine.ORACLE]: "OR",
  [Engine.CLICKHOUSE]: "CH",
  [Engine.TRINO]: "TR",
  [Engine.FIREBIRD]: "FB",
  [Engine.COCKROACHDB]: "CR",
  [Engine.DYNAMODB]: "DY",
  [Engine.MONGODB]: "MG",
  [Engine.REDIS]: "RD",
  [Engine.VALKEY]: "VK",
  [Engine.ELASTICSEARCH]: "ES",
  [Engine.OPENSEARCH]: "OS",
  [Engine.FILES]: "FI",
  [Engine.ACCESS]: "AC",
  [Engine.ACROSS]: "AX",
};

/** engineMark is an engine's two letters. */
export function engineMark(engine: Engine): string {
  return marks[engine] ?? "DB";
}

export function engineName(engine: Engine): string {
  return text[engine].name;
}

export function engineText(engine: Engine): EngineText {
  return text[engine];
}

/** speaksSql is an engine whose language is SQL, which its values may be copied as. */
export function speaksSql(engine: Engine): boolean {
  return text[engine].sql !== false;
}

/** takesInserts is an engine whose SQL has an INSERT, which its rows may be copied and exported as. */
export function takesInserts(engine: Engine): boolean {
  return speaksSql(engine) && text[engine].inserts !== false;
}

/** can reports a capability the server granted this connection; the server refuses the rest. */
export function can(connection: Connection, capability: Capability): boolean {
  return connection.capabilities.includes(capability);
}

/** supports reports a capability an engine declares, full or partial, before any connection to it is open. */
export function supports(traits: EngineTraits | undefined, capability: Capability): boolean {
  const level = traits?.support.find((s) => s.capability === capability)?.support;
  return level === Support.FULL || level === Support.PARTIAL;
}

/**
 * partly is what an engine says of a capability it has in part, as a sentence: what it leaves out or does its own
 * way. Empty where the engine has all of it, or none.
 */
export function partly(traits: EngineTraits | undefined, capability: Capability): string {
  const found = traits?.support.find((s) => s.capability === capability);
  if (!traits || found?.support !== Support.PARTIAL || found.note === "") {
    return "";
  }
  return `${engineName(traits.engine)}: ${found.note}.`;
}

/** kindCapability is the capability that adds and drops a constraint of kind on a table that exists. */
function kindCapability(kind: ConstraintKind): Capability {
  switch (kind) {
    case ConstraintKind.FOREIGN_KEY:
      return Capability.ALTER_FOREIGN_KEYS;
    case ConstraintKind.CHECK:
      return Capability.ALTER_CHECKS;
  }
  return Capability.ALTER_KEYS;
}

/** canAlterConstraint reports a constraint of kind the connection adds and drops on a table that exists. */
export function canAlterConstraint(connection: Connection, kind: ConstraintKind): boolean {
  return can(connection, kindCapability(kind));
}

/** lacking is what a control a capability's absence disables says. */
const lacking: Partial<Record<Capability, string>> = {
  [Capability.EDIT]: "dbSelect does not edit this database's rows",
  [Capability.IMPORT]: "dbSelect does not import into this database",
  [Capability.CREATE_TABLE]: "dbSelect does not create tables in this database",
  [Capability.ALTER_TABLE]: "dbSelect does not change this database's tables",
  [Capability.DROP_TABLE]: "dbSelect does not drop this database's tables",
  [Capability.SCHEMA_COMPARE]: "dbSelect does not compare this database's schemas",
  [Capability.DATA_COMPARE]: "dbSelect does not compare this database's rows",
  [Capability.RUN_ON_MANY]: "dbSelect runs a query on one of these databases at a time",
  [Capability.CONVERT]: "dbSelect does not convert this database",
  [Capability.TEST_DATA]: "dbSelect does not fill this database with test data",
  [Capability.DUMP_RESTORE]: "dbSelect does not run this database's dump and restore tools",
  [Capability.DEBUG_ROUTINES]: "dbSelect does not step through this database's routines",
};

/** noRowKey says why a table's rows take new rows and no change or deletion of one. */
export function noRowKey(engine: Engine): string {
  if (engine === Engine.CLICKHOUSE) {
    return "ClickHouse keeps no key unique, so its rows are inserted and never changed or deleted here.";
  }
  return "Changing or deleting a row needs a primary key, or a unique key over columns that cannot be NULL.";
}

/** lacks says why the connection cannot do what a capability names, or "" when it can. */
export function lacks(connection: Connection, capability: Capability): string {
  if (can(connection, capability)) {
    return "";
  }
  return `${engineName(connection.engine)}: ${lacking[capability] ?? "not supported here"}.`;
}
