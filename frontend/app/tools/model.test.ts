import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { DumpFormatSchema, DumpSwitchSchema } from "~/gen/dbselect/v1/connection_pb";
import { ToolRunEventSchema, type ToolRunEvent } from "~/gen/dbselect/v1/database_tools_pb";
import {
  fileName,
  formatOf,
  idle,
  KEPT,
  lastWords,
  nameOf,
  offered,
  reduce,
  reformatted,
  startsOn,
  toolOf,
  type Run,
  type Step,
} from "./model";
import { running } from "./lifecycle";

const custom = create(DumpFormatSchema, { id: "custom", label: "Custom", extension: ".dump" });
const plain = create(DumpFormatSchema, { id: "plain", label: "Plain SQL", extension: ".sql" });
const gzipped = create(DumpFormatSchema, { id: "gzip", label: "Gzip", extension: ".sql.gz" });

describe("fileName", () => {
  const day = new Date(2026, 10, 9);
  it("names a dump by its database, the day, and its format", () => {
    const tests: Record<string, { database: string; extension: string; want: string }> = {
      "a database": { database: "shop", extension: ".dump", want: "shop-2026-11-09.dump" },
      "a file by its name, without its own extension": {
        database: "/home/me/data/app.sqlite3",
        extension: ".sql",
        want: "app-2026-11-09.sql",
      },
      "a Windows path": {
        database: "C:\\data\\app.db",
        extension: ".sql",
        want: "app-2026-11-09.sql",
      },
      "what a file name cannot hold": {
        database: "sales: 2026 / Q4",
        extension: ".bacpac",
        want: "Q4-2026-11-09.bacpac",
      },
      "a service name with dots": {
        database: "FREEPDB1.example",
        extension: ".dmp",
        want: "FREEPDB1-2026-11-09.dmp",
      },
      "no name at all": {
        database: "",
        extension: ".archive",
        want: "database-2026-11-09.archive",
      },
    };
    for (const [name, tt] of Object.entries(tests)) {
      expect(fileName(tt.database, tt.extension, day), name).toBe(tt.want);
    }
  });
});

describe("nameOf", () => {
  it("names a database that is a path by its file", () => {
    const tests: Record<string, string> = {
      shop: "shop",
      "e2e.db": "e2e.db",
      "/var/lib/firebird/data/dbselect.fdb": "dbselect.fdb",
      "C:\\data\\app.fdb": "app.fdb",
      "employee/": "employee/",
      "": "",
    };
    for (const [database, want] of Object.entries(tests)) {
      expect(nameOf(database), database).toBe(want);
    }
  });
});

describe("a file's format", () => {
  it("is told from its extension, the longest that fits", () => {
    const formats = [custom, plain, gzipped];
    const tests: Record<string, string | undefined> = {
      "/tmp/shop.dump": "custom",
      "/tmp/shop.SQL": "plain",
      "/tmp/shop.sql.gz": "gzip",
      "/tmp/shop.tar": undefined,
      "": undefined,
    };
    for (const [path, want] of Object.entries(tests)) {
      expect(formatOf(path, formats)?.id, path).toBe(want);
    }
  });

  it("moves a path's extension with it, and leaves a path that had another alone", () => {
    expect(reformatted("/tmp/shop.dump", custom, plain)).toBe("/tmp/shop.sql");
    expect(reformatted("/tmp/shop.backup", custom, plain)).toBe("/tmp/shop.backup");
    expect(reformatted("", custom, plain)).toBe("");
    expect(reformatted("/tmp/shop.dump", undefined, plain)).toBe("/tmp/shop.dump");
  });
});

describe("switches", () => {
  const switches = [
    create(DumpSwitchSchema, { id: "no-owner", label: "No owner" }),
    create(DumpSwitchSchema, { id: "clean", label: "Clean first", restore: true }),
    create(DumpSwitchSchema, { id: "single", label: "All or nothing", restore: true, on: true }),
  ];
  it("are a dump's or a restore's, each starting as its engine says", () => {
    expect(offered(switches, false).map((s) => s.id)).toEqual(["no-owner"]);
    expect(offered(switches, true).map((s) => s.id)).toEqual(["clean", "single"]);
    expect(startsOn(switches, false)).toEqual([]);
    expect(startsOn(switches, true)).toEqual(["single"]);
  });
});

describe("toolOf", () => {
  it("is a command line's first word, without its directory", () => {
    const tests: Record<string, string> = {
      "pg_dump --host localhost shop": "pg_dump",
      "/usr/lib/postgresql/18/bin/pg_restore -d shop": "pg_restore",
      '"C:\\Program Files\\PostgreSQL\\18\\bin\\pg_dump.exe" --host db': "pg_dump",
      "'/opt/my tools/mysqldump' shop": "mysqldump",
      "": "",
    };
    for (const [command, want] of Object.entries(tests)) {
      expect(toolOf(command), command).toBe(want);
    }
  });
});

describe("lastWords", () => {
  it("are the tool's last line that names an error, not one that points at it", () => {
    const tests: Record<string, { lines: string[]; want: string | undefined }> = {
      "pg_dump's error, over the detail after it": {
        lines: [
          'pg_dump: dumping contents of table "public.orders"',
          "pg_dump: error: query failed: ERROR:  permission denied for table audit_log",
          "pg_dump: detail: Query was: LOCK TABLE public.audit_log IN ACCESS SHARE MODE",
        ],
        want: "pg_dump: error: query failed: ERROR:  permission denied for table audit_log",
      },
      "sqlite3's error, over the caret under it": {
        lines: [
          "Parse error near line 3: table e2e_customers already exists",
          "  CREATE TABLE e2e_customers (id INTEGER PRIMARY KEY, name TEXT NOT NULL",
          "               ^--- error here",
          "",
        ],
        want: "Parse error near line 3: table e2e_customers already exists",
      },
      "psql's, among what it set": {
        lines: ["SET", "SET", 'ERROR:  schema "shop" already exists', "SET"],
        want: 'ERROR:  schema "shop" already exists',
      },
      "a line that only names one, where none says more": {
        lines: ["starting", "fatal exception", "bye"],
        want: "fatal exception",
      },
      "the last line, where none names an error": { lines: ["one", "two", " "], want: "two" },
      "nothing, of a tool that said nothing": { lines: ["", " "], want: undefined },
    };
    for (const [name, tt] of Object.entries(tests)) {
      expect(lastWords(tt.lines), name).toBe(tt.want);
    }
  });
});

function event(init: MessageInitShape<typeof ToolRunEventSchema>["event"]): ToolRunEvent {
  return create(ToolRunEventSchema, { event: init });
}

function through(steps: Step[]): Run {
  return steps.reduce(reduce, idle);
}

describe("a run", () => {
  const begun: Step[] = [
    { type: "start", time: 1000 },
    {
      type: "events",
      events: [
        event({ case: "command", value: "pg_dump --format=custom shop" }),
        event({ case: "output", value: "pg_dump: dumping contents of table public.orders" }),
        event({ case: "bytes", value: 4096n }),
      ],
    },
  ];

  it("keeps what its events tell: the command, the tool's lines, the bytes so far", () => {
    const run = through(begun);
    expect(run).toMatchObject({
      phase: "running",
      command: "pg_dump --format=custom shop",
      lines: ["pg_dump: dumping contents of table public.orders"],
      bytes: 4096n,
    });
    expect(running(run)).toBe(true);
  });

  it("ends as its tool exits and its stream closes", () => {
    const end = (exitCode: number, bytes = 0n, serverFile = ""): Step => ({
      type: "events",
      events: [event({ case: "end", value: { exitCode, bytes, serverFile } })],
    });
    const closed = (cancelled = false, error?: unknown): Step => ({
      type: "closed",
      time: 9000,
      cancelled,
      error,
    });
    const refused = new Error("the file exists");
    const tests: Record<string, { steps: Step[]; want: Partial<Run> }> = {
      "a clean exit is done, with the file's size": {
        steps: [end(0, 8192n), closed()],
        want: { phase: "done", bytes: 8192n, endTime: 9000 },
      },
      "a dump the server keeps reports where, and no size": {
        steps: [end(0, 0n, "DATA_PUMP_DIR/shop.dmp"), closed()],
        want: {
          phase: "done",
          bytes: 4096n,
          ended: { exitCode: 0, serverFile: "DATA_PUMP_DIR/shop.dmp" },
        },
      },
      "an exit that is not clean failed": {
        steps: [end(1), closed()],
        want: { phase: "failed", ended: { exitCode: 1, serverFile: "" } },
      },
      "a refusal failed, with its words": {
        steps: [closed(false, refused)],
        want: { phase: "failed", error: refused },
      },
      "a stream that only stops failed": { steps: [closed()], want: { phase: "failed" } },
      "cancelled, however its stream ended": {
        steps: [{ type: "cancelling" }, closed(true, refused)],
        want: { phase: "cancelled" },
      },
      "cancelled after its tool was killed": {
        steps: [{ type: "cancelling" }, end(-1), closed(true)],
        want: { phase: "cancelled" },
      },
      "cancelled too late: the tool had finished": {
        steps: [{ type: "cancelling" }, end(0, 8192n), closed(true)],
        want: { phase: "done", error: undefined },
      },
    };
    for (const [name, tt] of Object.entries(tests)) {
      const run = through([...begun, ...tt.steps]);
      expect(run, name).toMatchObject(tt.want);
      expect(running(run), name).toBe(false);
    }
  });

  it("keeps the latest lines of a tool that writes many, and counts the rest", () => {
    const lines = Array.from({ length: KEPT + 25 }, (_, i) =>
      event({ case: "output", value: `${i}` }),
    );
    const run = through([
      { type: "start", time: 0 },
      { type: "events", events: lines },
    ]);
    expect([run.lines.length, run.cut, run.lines[0], run.lines.at(-1)]).toEqual([
      KEPT,
      25,
      "25",
      String(KEPT + 24),
    ]);
  });

  it("starts afresh each time, and goes back to nothing when asked", () => {
    const again = through([...begun, { type: "start", time: 5000 }]);
    expect(again).toEqual({ ...idle, phase: "running", startTime: 5000, endTime: 5000 });
    expect(through([...begun, { type: "reset" }])).toEqual(idle);
    // Cancelling says nothing of a run that has stopped.
    expect(through([{ type: "cancelling" }])).toEqual(idle);
  });
});
