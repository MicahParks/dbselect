package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

func TestBackupMatches(t *testing.T) {
	shop := func(schema string) func(t *testing.T) datacompare.Side {
		return func(t *testing.T) datacompare.Side {
			return datacompare.Side{DB: openShop(t).InSchema(schema), Schema: schema}
		}
	}
	// Two rows of the backup's, the second of them changed, and one it does not have.
	const file = "id,name,email,joined,credit,active\n1,Zoë Ångström,c1@example.com,2025-01-01T07:00:00,12.340,true\n" +
		"200,Customer 200,c200@example.com,2025-02-28 08:00,2468.01,0\n201,New,new@example.com,2026-01-01,0,1\n"
	const dump = dumpHead + "CREATE TABLE public.customers (id bigint NOT NULL, name text, email text, joined timestamp without time zone, credit numeric(12,4), active boolean);\n" +
		"COPY public.customers (id, name, email, joined, credit, active) FROM stdin;\n1\tZoë Ångström\tc1@example.com\t2025-01-01 07:00:00\t12.3400\tt\n200\tCustomer 200\tc200@example.com\t2025-02-28 08:00:00\t2468.0000\tf\n\\.\n" +
		"ALTER TABLE ONLY public.customers ADD CONSTRAINT customers_pkey PRIMARY KEY (id);\n" + dumpTail
	for name, tt := range map[string]struct {
		source, target func(t *testing.T) datacompare.Side
		spec           datacompare.Spec
		want           string
	}{
		"itself": {
			source: shop("sales"), target: shop("sales"), spec: datacompare.Spec{Source: "order_lines", Target: "order_lines"},
			want: "2400 same, 0 only in the source, 0 changed, 0 only in the target, 0 repeated",
		},
		"itself, by whole rows": {
			source: shop("dbo"), target: shop("dbo"), spec: datacompare.Spec{Source: "files", Target: "files", Whole: true},
			want: "2 same, 0 only in the source, 0 changed, 0 only in the target, 0 repeated",
		},
		"a file with a backup": {
			source: func(t *testing.T) datacompare.Side { return csvSide(t, file) }, target: shop("sales"), spec: datacompare.Spec{Source: "orders", Target: "customers"},
			want: "1 same, 1 only in the source, 1 changed, 198 only in the target, 0 repeated",
		},
		"a backup with a file": {
			source: shop("sales"), target: func(t *testing.T) datacompare.Side { return csvSide(t, file) },
			spec: datacompare.Spec{Source: "customers", Target: "orders", Key: []string{"id"}, SourceWhere: "id IN (1, 200)"},
			want: "1 same, 0 only in the source, 1 changed, 1 only in the target, 0 repeated",
		},
		"a dump with a backup": {
			source: func(t *testing.T) datacompare.Side { return dumpSide(t, dump, "public") }, target: shop("sales"), spec: datacompare.Spec{Source: "customers", Target: "customers"},
			want: "2 same, 0 only in the source, 0 changed, 198 only in the target, 0 repeated",
		},
		"a backup with a dump": {
			source: shop("sales"), target: func(t *testing.T) datacompare.Side { return dumpSide(t, dump, "public") }, spec: datacompare.Spec{Source: "customers", Target: "customers"},
			want: "2 same, 198 only in the source, 0 changed, 0 only in the target, 0 repeated",
		},
		"a cut backup": {
			source: shop("sales"), target: func(t *testing.T) datacompare.Side { return cutShop(t, "sales") }, spec: datacompare.Spec{Source: "orders", Target: "orders"},
			want: "sales.orders can't be read whole: the backup is cut short",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := matched(t, tt.source(t), tt.target(t), tt.spec); !strings.HasPrefix(got, tt.want) {
				t.Errorf("found %s, want %s", got, tt.want)
			}
		})
	}
}

func cutShop(t *testing.T, schema string) datacompare.Side {
	t.Helper()
	whole, err := os.ReadFile(shopBackup)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "cut.bak")
	if err := os.WriteFile(path, whole[:len(whole)*6/10], 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: proto.String(path)}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return datacompare.Side{DB: db.(engine.SchemaSource).InSchema(schema), Schema: schema}
}
