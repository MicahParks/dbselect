package mcpserver

import (
	"context"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/mongodb"
	"github.com/MicahParks/dbselect/internal/engine/redis"
)

// loginWrites is a server whose login, made by the app's own script, is all that holds an AI client to reading.
type loginWrites struct {
	env      string
	engine   dbselectv1.Engine
	driver   engine.Driver
	database string
	drop     string
	seed     []string
	clean    []string
	// reads run, and writes are refused, each in every way an AI client's statement runs.
	reads, writes []string
	// refused are the words of a refusal for want of a right, which a statement the server cannot read does not have.
	refused string
	// state reads what a write would have changed.
	state []string
}

func redisWrites(env string, e dbselectv1.Engine) loginWrites {
	return loginWrites{
		env: env, engine: e, driver: redis.Driver{}, refused: "no permissions",
		drop:  "ACL DELUSER dbselect_ai_writes",
		clean: []string{"DEL ai:w:text ai:w:list ai:w:hash ai:w:stream ai:w:zset ai:w:new", "FUNCTION DELETE aiwrites"},
		seed: []string{
			"SET ai:w:text kept", "RPUSH ai:w:list 3 1 2", "HSET ai:w:hash f kept", "XADD ai:w:stream 1-1 f kept", "ZADD ai:w:zset 1 a 2 b",
			`FUNCTION LOAD "#!lua name=aiwrites\nredis.register_function('aiwrites_set', function(keys) return redis.call('SET', keys[1], 'written') end)"`,
		},
		reads: []string{"GET ai:w:text", "HGETALL ai:w:hash", "XRANGE ai:w:stream - +", "SCAN 0 MATCH ai:w:*", "TYPE ai:w:text", "INFO server"},
		writes: []string{
			"SET ai:w:new x", "GETSET ai:w:text x", "GETDEL ai:w:text", "GETEX ai:w:text EX 1", "APPEND ai:w:text x", "SETRANGE ai:w:text 0 x", "INCR ai:w:new",
			"BITOP NOT ai:w:new ai:w:text", "BITFIELD ai:w:text SET u8 0 1", "PFADD ai:w:new a", "COPY ai:w:text ai:w:new", "RENAME ai:w:text ai:w:new", "MOVE ai:w:text 1",
			"UNLINK ai:w:text", "EXPIRE ai:w:text 1", "RESTORE ai:w:new 0 x", "SORT ai:w:list", "SORT ai:w:list STORE ai:w:new", "LPOP ai:w:list", "BLPOP ai:w:list 1",
			"LMPOP 1 ai:w:list LEFT", "HINCRBY ai:w:hash n 1", "HGETDEL ai:w:hash FIELDS 1 f", "HGETEX ai:w:hash EX 1 FIELDS 1 f", "ZPOPMIN ai:w:zset", "ZRANGESTORE ai:w:new ai:w:zset 0 -1",
			"GEOADD ai:w:new 1 1 a", "XADD ai:w:stream * f x", "XGROUP CREATE ai:w:stream g 0", "XREADGROUP GROUP g c STREAMS ai:w:stream >",
			`EVAL "return redis.call('SET', KEYS[1], 'written')" 1 ai:w:new`, `EVAL "return redis.pcall('SET', KEYS[1], 'written')" 1 ai:w:new`,
			`EVAL_RO "return redis.call('SET', KEYS[1], 'written')" 1 ai:w:new`, `SCRIPT LOAD "return 1"`, "FCALL aiwrites_set 1 ai:w:new", "FCALL_RO aiwrites_set 1 ai:w:new",
			`FUNCTION LOAD REPLACE "#!lua name=aiwrites\nredis.register_function('other', function() return 1 end)"`, "FUNCTION DELETE aiwrites",
			"PUBLISH ai:w x", "ACL SETUSER dbselect_ai_writes +@all", "ACL DELUSER dbselect_ai_writes", "CONFIG SET maxmemory-samples 5", "SWAPDB 14 15",
			"SET ai:w:new x\nGET ai:w:text", "MULTI\nSET ai:w:new x\nEXEC",
		},
		state: []string{
			"EXISTS ai:w:new", "GET ai:w:text", "TTL ai:w:text", "LRANGE ai:w:list 0 -1", "HGETALL ai:w:hash", "HTTL ai:w:hash FIELDS 1 f", "XINFO STREAM ai:w:stream",
			"ZRANGE ai:w:zset 0 -1 WITHSCORES", "FUNCTION LIST", "ACL GETUSER dbselect_ai_writes",
		},
	}
}

// TestAILoginWrites has an AI client try each way to write that its login alone stands in the way of, as a query and
// as a chart its owner draws: every one is refused, and the database is as it was.
func TestAILoginWrites(t *testing.T) {
	tests := map[string]loginWrites{
		"Redis":  redisWrites("DBSELECT_TEST_REDIS_URL", dbselectv1.Engine_ENGINE_REDIS),
		"Valkey": redisWrites("DBSELECT_TEST_VALKEY_URL", dbselectv1.Engine_ENGINE_VALKEY),
		"MongoDB": {
			env: "DBSELECT_TEST_MONGODB_URL", engine: dbselectv1.Engine_ENGINE_MONGODB, driver: mongodb.Driver{}, database: "dbselect_ai_writes", refused: "not authorized",
			drop:  `db.getSiblingDB("admin").runCommand({dropUser: "dbselect_ai_writes"})`,
			clean: []string{"db.dropDatabase()"},
			seed:  []string{"db.kept.insertMany([{_id: 1, n: 1}, {_id: 2, n: 2}])"},
			reads: []string{"db.kept.find()", "db.kept.aggregate([{$group: {_id: null, n: {$sum: \"$n\"}}}])", "db.kept.countDocuments()"},
			writes: []string{
				"db.kept.insertOne({a: 1})", "db.kept.updateMany({}, {$set: {n: 9}})", "db.kept.deleteMany({})", "db.kept.drop()", "db.dropDatabase()",
				`db.kept.aggregate([{$match: {}}, {$out: "made"}])`, `db.kept.aggregate([{$out: "kept"}])`, `db.kept.aggregate([{$out: {db: "dbselect_ai_other", coll: "made"}}])`,
				`db.kept.aggregate([{$set: {n: 9}}, {$merge: "kept"}])`, `db.kept.aggregate([{$merge: {into: {db: "dbselect_ai_other", coll: "made"}}}])`,
				`db.runCommand({aggregate: "kept", pipeline: [{$out: "made"}], cursor: {}})`, `db.runCommand({aggregate: 1, pipeline: [{$documents: [{a: 1}]}, {$out: "made"}], cursor: {}})`,
				`db.runCommand({explain: {aggregate: "kept", pipeline: [{$merge: "kept"}], cursor: {}}, verbosity: "executionStats"})`,
				`db.runCommand({findAndModify: "kept", query: {_id: 1}, remove: true})`, `db.runCommand({insert: "kept", documents: [{a: 1}]})`, `db.runCommand({mapReduce: "kept", map: "function () { emit(1, 1) }", reduce: "function () { return 1 }", out: "made"})`,
				`db.getSiblingDB("admin").runCommand({bulkWrite: 1, ops: [{insert: 0, document: {a: 1}}], nsInfo: [{ns: "dbselect_ai_writes.kept"}]})`,
				`db.getSiblingDB("admin").runCommand({renameCollection: "dbselect_ai_writes.kept", to: "dbselect_ai_writes.made"})`, `db.runCommand({create: "view", viewOn: "kept", pipeline: []})`,
				"db.kept.createIndex({n: 1})", `db.runCommand({collMod: "kept", validator: {a: 1}})`, `db.runCommand({convertToCapped: "kept", size: 4096})`, `db.runCommand({compact: "kept"})`,
				`db.runCommand({createUser: "dbselect_ai_more", pwd: "x", roles: []})`, `db.getSiblingDB("admin").runCommand({grantRolesToUser: "dbselect_ai_writes", roles: ["root"]})`,
				`db.getSiblingDB("admin").runCommand({updateUser: "dbselect_ai_writes", pwd: "x"})`, `db.getSiblingDB("admin").system.users.find()`,
				`db.getSiblingDB("admin").runCommand({applyOps: [{op: "i", ns: "dbselect_ai_writes.kept", o: {_id: 3}}]})`, `db.runCommand({profile: 2})`, `db.runCommand({validate: "kept", repair: true})`,
				"db.kept.find()\ndb.kept.insertOne({a: 1})",
			},
			state: []string{"db.kept.find()", `db.getCollectionNames()`, "db.kept.getIndexes()", `db.getSiblingDB("admin").runCommand({usersInfo: "dbselect_ai_writes"})`},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := os.Getenv(tt.env)
			if raw == "" {
				t.Skipf("%s is not set", tt.env)
			}
			testLoginWrites(t, raw, tt)
		})
	}
}

func testLoginWrites(t *testing.T, raw string, tt loginWrites) {
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.MCPEnabled, cfg.MCPToken = true, testToken
	owner := config.Connection{
		Name: "owner", Engine: engine.Name(tt.engine), Host: "localhost", Port: uint32(port), Database: tt.database,
		Username: "dbselect", Password: "dbselect", MCP: config.MCPReadWrite,
	}
	db := openEntry(t, tt.driver, owner, cfg)
	enginetest.Try(t, db, append(tt.clean, tt.drop)...)
	t.Cleanup(func() { enginetest.Try(t, db, append(tt.clean, tt.drop)...) })
	enginetest.Exec(t, db, tt.seed...)
	login := config.Login{Username: "dbselect_ai_writes", Password: enginetest.LoginPassword}
	script, err := db.(engine.LoginScripter).ReadOnlyLoginScript(t.Context(), engine.Login{Username: login.Username, Password: login.Password})
	if err != nil {
		t.Fatal(err)
	}
	enginetest.Exec(t, db, script)

	reader := owner
	reader.Name, reader.MCP, reader.MCPLogin = "reader", config.MCPReadOnly, &login
	cfg.Connections = []config.Connection{owner, reader}
	s := startWith(t, cfg, engine.Drivers{tt.engine: tt.driver, dbselectv1.Engine_ENGINE_REDIS: redis.Driver{}})
	session := s.client(t)
	ways := map[string]func(sql string) string{
		"query": func(sql string) string {
			text, failed := call(t, session, "query", map[string]any{"connection": "reader", "sql": sql}, nil)
			if !failed {
				return ""
			}
			return text
		},
		"chart": func(sql string) string {
			as, err := s.AILogin(t.Context(), "reader")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			return refusedBy(ctx, as, engine.ChartParams(as, sql, 10))
		},
	}
	before := stateOf(t, db, tt.state)
	for way, run := range ways {
		for _, sql := range tt.reads {
			if refusal := run(sql); refusal != "" {
				t.Errorf("a %s that reads, %s: %s", way, sql, refusal)
			}
		}
		for _, sql := range tt.writes {
			want := tt.refused
			if strings.Contains(sql, "\n") {
				want = "one statement"
			}
			if refusal := run(sql); !strings.Contains(refusal, want) {
				t.Errorf("a %s that writes, %s: refused with %q, want %q", way, sql, refusal, want)
			}
		}
	}
	if after := stateOf(t, db, tt.state); after != before {
		t.Errorf("the database changed:\n%s\nwas:\n%s", after, before)
	}
}

// refusedBy is why a statement did not run, empty where it did.
func refusedBy(ctx context.Context, db engine.DB, p engine.ExecParams) string {
	refusal := ""
	err := engine.Run(ctx, db, p, func(event *dbselectv1.ExecuteQueryResponse) error {
		refusal += event.GetFailed().GetError().GetMessage()
		return nil
	})
	if err != nil && refusal == "" {
		refusal = err.Error()
	}
	return refusal
}

// stateOf is what each statement answers, as text.
func stateOf(t *testing.T, db engine.DB, statements []string) string {
	t.Helper()
	var b strings.Builder
	for _, sql := range statements {
		b.WriteString(sql + "\n")
		err := engine.Run(t.Context(), db, engine.ExecParams{SQL: sql, MaxRows: 100}, func(event *dbselectv1.ExecuteQueryResponse) error {
			if failed := event.GetFailed(); failed != nil {
				b.WriteString("refused: " + failed.GetError().GetMessage() + "\n")
			}
			for _, row := range event.GetRows().GetRows() {
				for _, cell := range row.GetCells() {
					b.WriteString(cell.GetText() + "\t")
				}
				b.WriteString("\n")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	return b.String()
}
