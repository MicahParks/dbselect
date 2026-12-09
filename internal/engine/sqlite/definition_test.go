package sqlite

import (
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestRewrite(t *testing.T) {
	column := func(r *rewrite, name string) *columnDef {
		c := r.d.column(name)
		if c == nil {
			t.Fatalf("no column %s", name)
		}
		return c
	}
	tests := map[string]struct {
		text   string
		change func(r *rewrite) error
		want   string
	}{
		"nothing changed but the name": {
			text:   "CREATE TABLE t (\n  a INTEGER PRIMARY KEY AUTOINCREMENT, -- the id\n  b TEXT COLLATE NOCASE NOT NULL ON CONFLICT ABORT,\n  c AS (b || 'x') STORED\n) STRICT, WITHOUT ROWID",
			change: func(*rewrite) error { return nil },
			want:   "CREATE TABLE \"new_t\" (\n  a INTEGER PRIMARY KEY AUTOINCREMENT, -- the id\n  b TEXT COLLATE NOCASE NOT NULL ON CONFLICT ABORT,\n  c AS (b || 'x') STORED\n) STRICT, WITHOUT ROWID",
		},
		"a type": {
			text: "CREATE TABLE t (a VARCHAR(10) NOT NULL DEFAULT 'x', b)",
			change: func(r *rewrite) error {
				return r.alterColumn(column(r, "a"), dbselectv1.AlterColumn_builder{DataType: proto.String(" TEXT ")}.Build())
			},
			want: `CREATE TABLE "new_t" (a TEXT NOT NULL DEFAULT 'x', b)`,
		},
		"a type where there was none": {
			text: "CREATE TABLE t (a, b PRIMARY KEY)",
			change: func(r *rewrite) error {
				return r.alterColumn(column(r, "b"), dbselectv1.AlterColumn_builder{DataType: proto.String("INTEGER")}.Build())
			},
			want: `CREATE TABLE "new_t" (a, b INTEGER PRIMARY KEY)`,
		},
		"nullability and a default": {
			text: "CREATE TABLE t (a TEXT CONSTRAINT n NULL DEFAULT ('x' || 'y') CHECK (a <> ''), b DEFAULT -1 NOT NULL)",
			change: func(r *rewrite) error {
				if err := r.alterColumn(column(r, "a"), dbselectv1.AlterColumn_builder{Nullable: proto.Bool(false), DefaultValue: proto.String("'z'")}.Build()); err != nil {
					return err
				}
				return r.alterColumn(column(r, "b"), dbselectv1.AlterColumn_builder{Nullable: proto.Bool(true), DefaultValue: proto.String("")}.Build())
			},
			want: `CREATE TABLE "new_t" (a TEXT CHECK (a <> '') DEFAULT 'z' NOT NULL, b)`,
		},
		"a column dropped with what names it": {
			text: "CREATE TABLE t (a, b REFERENCES p, c CHECK (c > b), d, PRIMARY KEY (a, b), UNIQUE (d), CHECK (b > 0), FOREIGN KEY (d) REFERENCES p)",
			change: func(r *rewrite) error {
				r.dropColumn(column(r, "B"))
				return nil
			},
			want: `CREATE TABLE "new_t" (a, c, d, UNIQUE (d), FOREIGN KEY (d) REFERENCES p)`,
		},
		"the first part dropped": {
			text: "CREATE TABLE t (\n  a,\n  b\n)",
			change: func(r *rewrite) error {
				r.dropColumn(column(r, "a"))
				return nil
			},
			want: "CREATE TABLE \"new_t\" (\n  b\n)",
		},
		"one of a part's constraints": {
			text: "CREATE TABLE t (a, CHECK (a > 0) CHECK (a < 9), UNIQUE (a))",
			change: func(r *rewrite) error {
				return r.drop(target{kind: checkClause, place: 0, name: "t_a_check"})
			},
			want: `CREATE TABLE "new_t" (a, CHECK (a < 9), UNIQUE (a))`,
		},
		"a primary key on a column and a unique key by its columns": {
			text: "CREATE TABLE t (a INTEGER CONSTRAINT k PRIMARY KEY DESC AUTOINCREMENT NOT NULL, b UNIQUE, c, UNIQUE (b), UNIQUE (b, c))",
			change: func(r *rewrite) error {
				if err := r.drop(target{kind: primaryKeyClause}); err != nil {
					return err
				}
				return r.drop(target{kind: uniqueClause, columns: []string{"B"}})
			},
			want: `CREATE TABLE "new_t" (a INTEGER NOT NULL, b, c, UNIQUE (b, c))`,
		},
		"a constraint added": {
			text: "CREATE TABLE t (\n  a,\n  b\n)",
			change: func(r *rewrite) error {
				r.added = append(r.added, `UNIQUE ("a")`, "CHECK (b > 0)")
				return nil
			},
			want: "CREATE TABLE \"new_t\" (\n  a,\n  b,\n  UNIQUE (\"a\"),\n  CHECK (b > 0)\n)",
		},
		"quoted names": {
			text: "CREATE TABLE \"my \"\"t\"\"\" ([a b] \"VARCHAR\"(10), `c``d` INT, 'e' TEXT)",
			change: func(r *rewrite) error {
				return r.alterColumn(column(r, "a b"), dbselectv1.AlterColumn_builder{DataType: proto.String("TEXT")}.Build())
			},
			want: "CREATE TABLE \"new_t\" ([a b] TEXT, `c``d` INT, 'e' TEXT)",
		},
		"a foreign key's clauses": {
			text: "CREATE TABLE t (a REFERENCES p (x) ON DELETE SET NULL ON UPDATE NO ACTION MATCH FULL NOT DEFERRABLE INITIALLY DEFERRED NOT NULL, b)",
			change: func(r *rewrite) error {
				return r.drop(target{kind: foreignKeyClause, place: 0})
			},
			want: `CREATE TABLE "new_t" (a NOT NULL, b)`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			d, err := parseDefinition(tc.text)
			if err != nil {
				t.Fatal(err)
			}
			r := newRewrite(d)
			if err := tc.change(r); err != nil {
				t.Fatal(err)
			}
			if got := r.render("new_t"); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestLabel(t *testing.T) {
	d, err := parseDefinition(`CREATE TABLE pets (
		id INTEGER PRIMARY KEY,
		owner REFERENCES people,
		legs INT CONSTRAINT legs_min CHECK (legs >= 0) CHECK (legs < 9),
		CHECK (owner > 0),
		CHECK (1),
		CHECK ("OWNER" < 100),
		CONSTRAINT pets_check UNIQUE (legs),
		FOREIGN KEY (id, owner) REFERENCES x
	)`)
	if err != nil {
		t.Fatal(err)
	}
	d.label("pets")
	var got []string
	for _, c := range d.clauses {
		if c.constraint() {
			got = append(got, c.label)
		}
	}
	want := []string{"pets_pkey", "pets_owner_fkey", "legs_min", "pets_legs_check", "pets_owner_check", "pets_check1", "pets_owner_check1", "pets_check", "pets_id_owner_fkey"}
	if !slices.Equal(got, want) {
		t.Errorf("labels = %q, want %q", got, want)
	}
}

func TestParseRefusals(t *testing.T) {
	refused := map[string]string{
		"a virtual table":     "CREATE VIRTUAL TABLE t USING fts5(a)",
		"no body":             "CREATE TABLE t AS SELECT 1",
		"an unclosed body":    "CREATE TABLE t (a, b",
		"an unclosed string":  "CREATE TABLE t (a DEFAULT 'x)",
		"an unknown clause":   "CREATE TABLE t (a PRIMARY)",
		"an unclosed bracket": "CREATE TABLE t ([a)",
	}
	for name, text := range refused {
		t.Run(name, func(t *testing.T) {
			if _, err := parseDefinition(text); !errors.Is(err, errDefinition) {
				t.Errorf("err = %v", err)
			}
		})
	}
}
