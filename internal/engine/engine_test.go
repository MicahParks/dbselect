package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

type core struct{ DB }

type explaining struct{ core }

func (explaining) Explains() {}

type everything struct{ explaining }

func (everything) Activity(context.Context) (Activity, error) { return Activity{}, nil }
func (everything) Terminate(context.Context, Session) error   { return nil }
func (everything) CancelQuery(context.Context, Session) error { return nil }
func (everything) PreviewDelete(context.Context, string, string, []*dbselectv1.RowKey) ([]*dbselectv1.DependentRows, error) {
	return nil, nil
}
func (everything) ApplyCascade(context.Context, string, string, Changes) (uint64, []string, []*dbselectv1.DependentRows, error) {
	return 0, nil, nil, nil
}
func (everything) AltersColumns()                                            {}
func (everything) AltersKeys()                                               {}
func (everything) AltersForeignKeys()                                        {}
func (everything) AltersChecks()                                             {}
func (everything) CreatesIndexes()                                           {}
func (everything) RollsBackDDL()                                             {}
func (everything) Databases(context.Context) ([]*dbselectv1.Database, error) { return nil, nil }
func (everything) Clone(context.Context, string) (DB, error)                 { return nil, nil }
func (everything) Plan(context.Context, string, string, Changes) ([]Statement, error) {
	return nil, nil
}
func (everything) Apply(context.Context, []Statement) error { return nil }
func (everything) BeginImport(context.Context, string, string, []string) (Import, error) {
	return nil, nil
}
func (everything) ApplyDDL(context.Context, []Statement) (int, error) { return 0, nil }
func (everything) PlanCreate(string, string, *dbselectv1.TableSpec) ([]Statement, error) {
	return nil, nil
}
func (everything) PlanAlter(context.Context, string, string, []*dbselectv1.TableChange) ([]Statement, error) {
	return nil, nil
}
func (everything) PlanDrop(string, string) ([]Statement, error) { return nil, nil }
func (everything) QueriesReadOnly()                             {}
func (everything) HoldsTransactions()                           {}

func TestCapabilities(t *testing.T) {
	tests := map[string]struct {
		db   DB
		want []dbselectv1.Capability
	}{
		"the core alone": {db: core{}},
		"one capability": {db: explaining{}, want: []dbselectv1.Capability{dbselectv1.Capability_CAPABILITY_EXPLAIN}},
		"every capability": {db: everything{}, want: []dbselectv1.Capability{
			dbselectv1.Capability_CAPABILITY_EXPLAIN,
			dbselectv1.Capability_CAPABILITY_ACTIVITY,
			dbselectv1.Capability_CAPABILITY_CASCADE_DELETE,
			dbselectv1.Capability_CAPABILITY_OTHER_DATABASES,
			dbselectv1.Capability_CAPABILITY_ALTER_COLUMN,
			dbselectv1.Capability_CAPABILITY_ALTER_KEYS,
			dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL,
			dbselectv1.Capability_CAPABILITY_EDIT,
			dbselectv1.Capability_CAPABILITY_IMPORT,
			dbselectv1.Capability_CAPABILITY_CREATE_TABLE,
			dbselectv1.Capability_CAPABILITY_ALTER_TABLE,
			dbselectv1.Capability_CAPABILITY_DROP_TABLE,
			dbselectv1.Capability_CAPABILITY_TRANSACTIONS,
			dbselectv1.Capability_CAPABILITY_AI_READ_ONLY,
			dbselectv1.Capability_CAPABILITY_CANCEL_QUERY,
			dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION,
			dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS,
			dbselectv1.Capability_CAPABILITY_ALTER_CHECKS,
			dbselectv1.Capability_CAPABILITY_CREATE_INDEX,
		}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Capabilities(tt.db); !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// declaring is a declaration of every capability, full where in.
func declaring(in ...dbselectv1.Capability) []Support {
	var out []Support
	for _, c := range capabilities {
		if slices.Contains(in, c.capability) {
			out = append(out, Full(c.capability, ""))
		} else {
			out = append(out, None(c.capability, ""))
		}
	}
	return out
}

func TestCheckDeclaration(t *testing.T) {
	explain := dbselectv1.Capability_CAPABILITY_EXPLAIN
	tests := map[string]struct {
		db      DB
		support []Support
		analyze bool
		wantErr string
	}{
		"the core, nothing declared":   {db: core{}, support: declaring()},
		"ANALYZE beside EXPLAIN":       {db: explaining{}, support: declaring(explain), analyze: true},
		"ANALYZE without EXPLAIN":      {db: core{}, support: declaring(), analyze: true, wantErr: "ExplainAnalyze without EXPLAIN"},
		"one capability, declared":     {db: explaining{}, support: declaring(explain)},
		"partial with its note":        {db: explaining{}, support: append(declaring()[1:], Partial(explain, "why"))},
		"not applicable with its note": {db: core{}, support: append(declaring()[1:], NotApplicable(explain, "why"))},
		"declared, not implemented":    {db: core{}, support: declaring(explain), wantErr: "CAPABILITY_EXPLAIN is declared SUPPORT_FULL"},
		"implemented, declared none":   {db: explaining{}, support: declaring(), wantErr: "CAPABILITY_EXPLAIN is declared SUPPORT_NONE"},
		"implemented, declared n/a":    {db: explaining{}, support: append(declaring()[1:], NotApplicable(explain, "why")), wantErr: "is declared SUPPORT_NOT_APPLICABLE"},
		"left out":                     {db: core{}, support: declaring()[1:], wantErr: "CAPABILITY_EXPLAIN is not declared"},
		"declared twice":               {db: core{}, support: append(declaring(), None(explain, "")), wantErr: "declared twice"},
		"partial with no note":         {db: explaining{}, support: append(declaring()[1:], Partial(explain, "")), wantErr: "no note"},
		"not applicable with no note":  {db: core{}, support: append(declaring()[1:], NotApplicable(explain, "")), wantErr: "no note"},
		"a declaration with no level":  {db: core{}, support: append(declaring()[1:], Support{Capability: explain}), wantErr: "no level"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := CheckDeclaration(Traits{Support: tt.support, ExplainAnalyze: tt.analyze}, tt.db)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("got %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestFeatures(t *testing.T) {
	ids := make(map[string]bool)
	rows := make(map[dbselectv1.Capability]int)
	for _, f := range Features {
		if f.ID == "" || f.Group == "" || f.Label == "" || ids[f.ID] {
			t.Errorf("feature %+v: an id, a group, and a label, the id once", f)
		}
		ids[f.ID] = true
		kinds := 0
		for _, is := range []bool{f.Core, f.derive != nil, f.Capability != dbselectv1.Capability_CAPABILITY_UNSPECIFIED} {
			if is {
				kinds++
			}
		}
		if kinds != 1 {
			t.Errorf("%s is core, derived, or a capability's, and only one", f.ID)
		}
		rows[f.Capability]++
	}
	for _, c := range capabilities {
		if rows[c.capability] != 1 {
			t.Errorf("%s has %d rows", c.capability, rows[c.capability])
		}
	}
}

func TestTable(t *testing.T) {
	file := Traits{
		Engine:   dbselectv1.Engine_ENGINE_SQLITE,
		Name:     "SQLite",
		Rank:     11,
		Versions: []string{"3.54"},
		File:     true,
		Support:  append(declaring()[1:], NotApplicable(dbselectv1.Capability_CAPABILITY_EXPLAIN, "no server")),
	}
	server := Traits{
		Engine:        dbselectv1.Engine_ENGINE_POSTGRESQL,
		Name:          "PostgreSQL",
		TLSModes:      []string{"require"},
		FormatDialect: "postgresql",
		Support:       append(declaring(dbselectv1.Capability_CAPABILITY_EDIT)[1:], Partial(dbselectv1.Capability_CAPABILITY_EXPLAIN, "plans only")),
	}
	table := Table([]Traits{file, server})
	if len(table.Features) != len(Features) || table.Features[0] != (TableFeature{ID: "file", Group: "Connect", Label: Features[0].Label}) {
		t.Errorf("features = %+v", table.Features)
	}
	if len(table.Engines) != 2 || table.Engines[0].ID != "postgresql" || table.Engines[1].ID != "sqlite" || table.Engines[1].Rank != 11 || table.Engines[1].Versions[0] != "3.54" {
		t.Errorf("engines = %+v", table.Engines)
	}
	tests := map[string]struct {
		engine, feature string
		want            TableCell
	}{
		"a file opens a file":           {engine: "sqlite", feature: "file", want: TableCell{Level: "full"}},
		"a server opens none":           {engine: "postgresql", feature: "file", want: TableCell{Level: "not_applicable", Note: "a database server"}},
		"a file has no SSH tunnel":      {engine: "sqlite", feature: "ssh", want: TableCell{Level: "not_applicable", Note: aFile}},
		"a server has one":              {engine: "postgresql", feature: "ssh", want: TableCell{Level: "full", Note: "through the SSH agent"}},
		"TLS where it has modes":        {engine: "postgresql", feature: "tls", want: TableCell{Level: "full"}},
		"Format where it has a dialect": {engine: "postgresql", feature: "format", want: TableCell{Level: "full"}},
		"no Format without one":         {engine: "sqlite", feature: "format", want: TableCell{Level: "none"}},
		"the core everywhere":           {engine: "sqlite", feature: "charts", want: TableCell{Level: "full"}},
		"a capability declared":         {engine: "postgresql", feature: "edit", want: TableCell{Level: "full"}},
		"partial with its note":         {engine: "postgresql", feature: "explain", want: TableCell{Level: "partial", Note: "plans only"}},
		"not applicable with its note":  {engine: "sqlite", feature: "explain", want: TableCell{Level: "not_applicable", Note: "no server"}},
		"none":                          {engine: "sqlite", feature: "edit", want: TableCell{Level: "none"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := table.Support[tt.engine][tt.feature]; got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// checking alters checks alone.
type checking struct{ core }

func (checking) AltersChecks() {}

func TestRefused(t *testing.T) {
	check := dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: new("a > 0")}.Build()
	unique := dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: []string{"a"}}.Build()
	foreign := dbselectv1.DropConstraint_builder{Name: new("f"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum()}.Build()
	tests := map[string]struct {
		db      DB
		change  *dbselectv1.TableChange
		refused string
	}{
		"a column added, on the core":       {db: checking{}, change: dbselectv1.TableChange_builder{DropColumn: new("a")}.Build()},
		"a check, by an engine of checks":   {db: checking{}, change: dbselectv1.TableChange_builder{AddConstraint: check}.Build()},
		"a key, by an engine of checks":     {db: checking{}, change: dbselectv1.TableChange_builder{AddConstraint: unique}.Build(), refused: "a key"},
		"a foreign key dropped":             {db: checking{}, change: dbselectv1.TableChange_builder{DropConstraint: foreign}.Build(), refused: "a foreign key"},
		"an index":                          {db: checking{}, change: dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Columns: []string{"a"}}.Build()}.Build(), refused: "an index"},
		"a column changed":                  {db: checking{}, change: dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new("a"), DataType: new("int")}.Build()}.Build(), refused: "a column's type"},
		"every change, by every capability": {db: everything{}, change: dbselectv1.TableChange_builder{AddConstraint: unique}.Build()},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := Refused(tt.db, []*dbselectv1.TableChange{tt.change})
			if tt.refused == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), tt.refused) {
				t.Errorf("err = %v, want one naming %s", err, tt.refused)
			}
		})
	}
}

func TestRunReadOnlyNeedsTheCapability(t *testing.T) {
	err := Run(t.Context(), core{}, ExecParams{SQL: "SELECT 1", ReadOnly: true}, nil)
	if !errors.Is(err, ErrUnsupported) {
		t.Errorf("got %v, want ErrUnsupported", err)
	}
}

func TestOfURL(t *testing.T) {
	const elasticsearch = dbselectv1.Engine_ENGINE_ELASTICSEARCH
	tests := map[string]struct {
		url    string
		picked dbselectv1.Engine
		want   dbselectv1.Engine
	}{
		"postgres":                   {url: "postgres://u@h/d", want: dbselectv1.Engine_ENGINE_POSTGRESQL},
		"postgresql":                 {url: "postgresql://u@h/d", want: dbselectv1.Engine_ENGINE_POSTGRESQL},
		"an upper-case scheme":       {url: "POSTGRES://u@h/d", want: dbselectv1.Engine_ENGINE_POSTGRESQL},
		"keyword and value":          {url: "host=h dbname=d user=u", want: dbselectv1.Engine_ENGINE_POSTGRESQL},
		"mysql":                      {url: "mysql://u@h/d", want: dbselectv1.Engine_ENGINE_MYSQL},
		"mariadb":                    {url: "mariadb://u@h/d", want: dbselectv1.Engine_ENGINE_MARIADB},
		"sqlite":                     {url: "sqlite:/data/app.db", want: dbselectv1.Engine_ENGINE_SQLITE},
		"sqlserver":                  {url: "sqlserver://sa@db:1433?database=app", want: dbselectv1.Engine_ENGINE_SQLSERVER},
		"oracle":                     {url: "oracle://u@h:1521/FREEPDB1", want: dbselectv1.Engine_ENGINE_ORACLE},
		"clickhouse":                 {url: "clickhouse://u@h:9000/default", want: dbselectv1.Engine_ENGINE_CLICKHOUSE},
		"trino":                      {url: "trino://u@h:8080/hive/sales", want: dbselectv1.Engine_ENGINE_TRINO},
		"an unknown scheme":          {url: "db2://u@h/d", want: dbselectv1.Engine_ENGINE_POSTGRESQL},
		"empty":                      {url: "", want: dbselectv1.Engine_ENGINE_POSTGRESQL},
		"https, picked":              {url: "https://elastic:password@localhost:9200", picked: elasticsearch, want: elasticsearch},
		"http, picked":               {url: "http://localhost:9200", picked: dbselectv1.Engine_ENGINE_OPENSEARCH, want: dbselectv1.Engine_ENGINE_OPENSEARCH},
		"https, nothing picked":      {url: "https://localhost:9200", want: dbselectv1.Engine_ENGINE_POSTGRESQL},
		"a scheme of another engine": {url: "mysql://u@h/d", picked: elasticsearch, want: dbselectv1.Engine_ENGINE_MYSQL},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := OfURL(tt.url, tt.picked); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	for _, name := range Names() {
		e, ok := ByName(name)
		if !ok || Name(e) != name {
			t.Errorf("Name(ByName(%q)) = %q", name, Name(e))
		}
	}
	if got := Name(dbselectv1.Engine_ENGINE_UNSPECIFIED); got != "" {
		t.Errorf("an engine with no name is called %q", got)
	}
}

func TestRedactURL(t *testing.T) {
	tests := map[string]struct {
		url     string
		want    string
		wantErr bool
	}{
		"a user's password":                {url: "postgres://admin:hunter2@db.example.com:5432/prod", want: "postgres://admin@db.example.com:5432/prod"},
		"no password":                      {url: "postgres://admin@db.example.com/prod?sslmode=require", want: "postgres://admin@db.example.com/prod?sslmode=require"},
		"no user":                          {url: "postgres://db.example.com/prod", want: "postgres://db.example.com/prod"},
		"an empty password":                {url: "postgres://admin:@db.example.com/prod", want: "postgres://admin@db.example.com/prod"},
		"a password parameter":             {url: "postgres://db.example.com/prod?user=admin&password=hunter2&sslmode=require", want: "postgres://db.example.com/prod?sslmode=require&user=admin"},
		"a key's password":                 {url: "postgresql://admin@db.example.com/prod?sslpassword=hunter2", want: "postgresql://admin@db.example.com/prod"},
		"an escaped password":              {url: "postgres://admin:p%40ss%2Fword@db.example.com/prod", want: "postgres://admin@db.example.com/prod"},
		"mysql":                            {url: "mysql://root:hunter2@127.0.0.1:3306/app?tls=required", want: "mysql://root@127.0.0.1:3306/app?tls=required"},
		"mariadb":                          {url: "mariadb://root:hunter2@127.0.0.1/app", want: "mariadb://root@127.0.0.1/app"},
		"a file has none":                  {url: "sqlite:/data/a:b.db", want: "sqlite:/data/a:b.db"},
		"sql server, both ways":            {url: "sqlserver://sa:hunter2@db:1433?database=app&Password=hunter2", want: "sqlserver://sa@db:1433?database=app"},
		"oracle and its wallet":            {url: "oracle://app:hunter2@db:1521/FREEPDB1?WALLET=%2Fw&WALLET+PASSWORD=hunter2", want: "oracle://app@db:1521/FREEPDB1?WALLET=%2Fw"},
		"trino and its tokens":             {url: "trino://app:hunter2@db:8443/hive?SSL=true&accessToken=hunter2&oauth2ClientSecret=hunter2&source=x", want: "trino://app@db:8443/hive?SSL=true&source=x"},
		"trino's keys and credentials":     {url: "trino://app@db:8443?SSLClientKey=hunter2&extra_credentials=k%3Ahunter2", want: "trino://app@db:8443"},
		"mongodb's secrets":                {url: "mongodb+srv://app:hunter2@c.example.net/shop?authMechanismProperties=AWS_SESSION_TOKEN:hunter2&tlsCertificateKeyFilePassword=hunter2&w=majority", want: "mongodb+srv://app@c.example.net/shop?w=majority"},
		"mongodb's key by its old name":    {url: "mongodb://app@db/shop?sslClientCertificateKeyPassword=hunter2&w=1", want: "mongodb://app@db/shop?w=1"},
		"mongodb's other separator":        {url: "mongodb://app@db/shop?w=1;tlsCertificateKeyFilePassword=hunter2;ssl=true", want: "mongodb://app@db/shop?ssl=true&w=1"},
		"mongodb's, and no secret":         {url: "mongodb://app@db/shop?w=1;ssl=true", want: "mongodb://app@db/shop?w=1;ssl=true"},
		"a secret after another separator": {url: "sqlserver://sa@db?database=app;password=hunter2&encrypt=true", want: "sqlserver://sa@db?encrypt=true"},
		"another separator, and no secret": {url: "sqlserver://sa@db?database=app;x=1", want: "sqlserver://sa@db?database=app;x=1"},
		"sql server's new password":        {url: "sqlserver://sa:hunter2@db?Change+Password=hunter3", want: "sqlserver://sa@db"},
		"oracle by the system's login":     {url: "oracle://db/s?AUTH+TYPE=OS&OS+USER=me&OS+PASS=hunter2&os%20password%20hash=hunter2", want: "oracle://db/s?AUTH+TYPE=OS&OS+USER=me"},
		"oracle's token":                   {url: "oracle://db/s?TOKEN=hunter2&TOKEN+PRIVATE+KEY=hunter2&TOKEN+FILE=%2Ft", want: "oracle://db/s?TOKEN+FILE=%2Ft"},
		"clickhouse's proxy":               {url: "clickhouse://app@db/d?http_proxy=http%3A%2F%2Fme%3Ahunter2%40proxy%3A3128&secure=true", want: "clickhouse://app@db/d?http_proxy=http%3A%2F%2Fme%40proxy%3A3128&secure=true"},
		"a proxy without a password":       {url: "clickhouse://db/d?secure=true&http_proxy=http://proxy:3128", want: "clickhouse://db/d?secure=true&http_proxy=http://proxy:3128"},
		"elasticsearch's API key":          {url: "elasticsearch://db:9200?tls=verify&api_key=aGk6dGhlcmU=", want: "elasticsearch://db:9200?tls=verify"},
		"an https URL's password":          {url: "https://elastic:hunter2@db:9200", want: "https://elastic@db:9200"},
		"keyword and value":                {url: "host=db.example.com user=admin password=hunter2 dbname=prod", want: "host=db.example.com user=admin dbname=prod"},
		"a quoted value":                   {url: `host=h password='hun ter\'2' user='a b'`, want: `host=h user='a b'`},
		"spaces around the sign":           {url: "host = h  password = hunter2\tsslpassword=x", want: "host=h"},
		"keyword and value without one":    {url: "host=h dbname=d", want: "host=h dbname=d"},
		"a URL that does not parse":        {url: "postgres://admin:hunter2@[db/prod", wantErr: true},
		"a quote left open":                {url: "host=h password='hunter2", wantErr: true},
		"text that is neither":             {url: "db.example.com", wantErr: true},
		"empty":                            {url: "", want: ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := RedactURL(tt.url)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("got %q, want an error", got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("got %q, %v, want %q", got, err, tt.want)
			}
			// A keyring finds its secret by the URL beside it, which an earlier version may have written.
			if earlier, err := RedactURLAsEarlier(tt.url); err != nil {
				t.Error(err)
			} else if again, err := RedactURL(earlier); err != nil || again != got {
				t.Errorf("of the URL kept earlier: %q, %v, want %q", again, err, got)
			}
		})
	}
}

func TestHolders(t *testing.T) {
	if got := Holders(3, []int64{10, 3, 0, 9, 10}); !slices.Equal(got, []int64{9, 10}) {
		t.Errorf("by number: %v", got)
	}
	if got := Holders("c", []string{"b", "c", "", "a", "b"}); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("by name: %v", got)
	}
}
