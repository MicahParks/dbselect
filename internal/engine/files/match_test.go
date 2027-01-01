package files

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

// matched compares two sides' tables and says what was found, and the first of each kind of difference.
func matched(t *testing.T, source, target datacompare.Side, spec datacompare.Spec) string {
	t.Helper()
	plan, err := datacompare.NewPlan(t.Context(), source, target, []datacompare.Spec{spec}, true)
	if err != nil {
		t.Fatal(err)
	}
	r, err := plan.Compare(t.Context(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	one := r.Tables[0]
	if one.Err != nil || plan.Tables[0].Why != "" {
		return fmt.Sprint(one.Err, plan.Tables[0].Why)
	}
	return fmt.Sprintf("%d same, %d only in the source, %d changed, %d only in the target, %d repeated",
		one.Same, one.Count(datacompare.Insert), one.Count(datacompare.Update), one.Count(datacompare.Delete), one.Repeated)
}

func csvSide(t *testing.T, content string) datacompare.Side {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orders.csv")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return datacompare.Side{DB: db.(engine.DataSource), Schema: "main"}
}

func dumpSide(t *testing.T, content, schema string) datacompare.Side {
	t.Helper()
	return datacompare.Side{DB: openText(t, content).(engine.SchemaSource).InSchema(schema), Schema: schema}
}

func TestDumpMatches(t *testing.T) {
	const table = "CREATE TABLE public.orders (id integer NOT NULL, total numeric(10,2), paid boolean, at timestamp with time zone, note text);\n"
	const key = "ALTER TABLE ONLY public.orders ADD CONSTRAINT orders_pkey PRIMARY KEY (id);\n"
	copied := func(rows ...string) string {
		return dumpHead + table + "COPY public.orders (id, total, paid, at, note) FROM stdin;\n" + strings.Join(rows, "\n") + "\n\\.\n" + key + dumpTail
	}
	whole := copied("10\t1.50\tt\t2026-01-02 03:04:05+00\tJane", "9\t2.00\tf\t\\N\t\\N", "8\t3.00\tf\t\\N\t")
	inserted := dumpHead + table + "INSERT INTO public.orders VALUES (8, 3.00, false, NULL, '');\nINSERT INTO public.orders VALUES (9, 2.00, false, NULL, NULL);\n" +
		"INSERT INTO public.orders VALUES (10, 1.50, true, '2026-01-02 03:04:05+00', 'Jane');\n" + key + dumpTail
	file := "id,total,paid,at,note\n9,2,false,,\n8,3,no,,\"\"\n10,1.5,true,2026-01-02T04:04:05+01:00,Jane\n"
	spec := datacompare.Spec{Source: "orders", Target: "orders"}
	same := "3 same, 0 only in the source, 0 changed, 0 only in the target, 0 repeated"
	for name, tt := range map[string]struct {
		source, target func(t *testing.T) datacompare.Side
		spec           func(s *datacompare.Spec)
		want           string
	}{
		"a file with a dump": {
			source: func(t *testing.T) datacompare.Side { return csvSide(t, file) },
			target: func(t *testing.T) datacompare.Side { return dumpSide(t, whole, "public") }, want: same,
		},
		"a dump with a file": {
			source: func(t *testing.T) datacompare.Side { return dumpSide(t, whole, "public") },
			target: func(t *testing.T) datacompare.Side { return csvSide(t, file) }, want: same,
		},
		"two ways to dump": {
			source: func(t *testing.T) datacompare.Side { return dumpSide(t, whole, "public") },
			target: func(t *testing.T) datacompare.Side { return dumpSide(t, inserted, "public") }, want: same,
		},
		"whole rows": {
			source: func(t *testing.T) datacompare.Side { return dumpSide(t, whole, "public") },
			target: func(t *testing.T) datacompare.Side { return csvSide(t, file+"9,2.0,false,,\n") },
			spec:   func(s *datacompare.Spec) { s.Whole = true },
			want:   "3 same, 0 only in the source, 0 changed, 1 only in the target, 0 repeated",
		},
		"differences": {
			source: func(t *testing.T) datacompare.Side {
				return dumpSide(t, copied("1\t1.00\tt\t\\N\tJane", "2\t2.00\tt\t\\N\ta", "3\t3.00\tt\t\\N\ta", "5\t1.00\tt\t\\N\ta"), "public")
			},
			target: func(t *testing.T) datacompare.Side {
				return csvSide(t, "id,total,paid,at,note\n1,1.004,yes,,JANE\n2,2.5,true,,a\n4,1,true,,a\n5,1,true,,a\n5,1,true,,a\n")
			},
			spec: func(s *datacompare.Spec) {
				s.Rules = []datacompare.Rule{{Target: "total", Numbers: new(0.01)}, {Target: "note", IgnoreCase: true}}
			},
			want: "1 same, 1 only in the source, 1 changed, 1 only in the target, 1 repeated",
		},
		"a condition": {
			source: func(t *testing.T) datacompare.Side { return dumpSide(t, whole, "public") },
			target: func(t *testing.T) datacompare.Side { return csvSide(t, file) },
			spec:   func(s *datacompare.Spec) { s.SourceWhere, s.TargetWhere = "id > 8", "note = 'Jane'" },
			want:   "1 same, 1 only in the source, 0 changed, 0 only in the target, 0 repeated",
		},
		"a cut dump": {
			source: func(t *testing.T) datacompare.Side {
				return dumpSide(t, whole[:strings.Index(whole, "8\t3.00")], "public")
			},
			target: func(t *testing.T) datacompare.Side { return csvSide(t, file) },
			spec:   func(s *datacompare.Spec) { s.Key = []string{"id"} },
			want:   "the dump is cut short in orders",
		},
	} {
		t.Run(name, func(t *testing.T) {
			asked := spec
			if tt.spec != nil {
				tt.spec(&asked)
			}
			if got := matched(t, tt.source(t), tt.target(t), asked); !strings.HasPrefix(got, tt.want) {
				t.Errorf("found %s, want %s", got, tt.want)
			}
		})
	}
}
