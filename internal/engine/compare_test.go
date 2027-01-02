package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func columnOf(name, dataType string, nullable bool, defaultValue string) *dbselectv1.ColumnDetails {
	return dbselectv1.ColumnDetails_builder{
		Name:         proto.String(name),
		DataType:     proto.String(dataType),
		Nullable:     proto.Bool(nullable),
		DefaultValue: proto.String(defaultValue),
	}.Build()
}

func tableOf(schema, name string, columns ...*dbselectv1.ColumnDetails) *dbselectv1.RelationDetails {
	return dbselectv1.RelationDetails_builder{
		Schema:  proto.String(schema),
		Name:    proto.String(name),
		Kind:    dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(),
		Columns: columns,
	}.Build()
}

func viewOf(schema, name, query string) *dbselectv1.RelationDetails {
	return dbselectv1.RelationDetails_builder{
		Schema:    proto.String(schema),
		Name:      proto.String(name),
		Kind:      dbselectv1.RelationKind_RELATION_KIND_VIEW.Enum(),
		ViewQuery: proto.String(query),
	}.Build()
}

func constraintOf(name string, kind dbselectv1.ConstraintKind, columns ...string) *dbselectv1.Constraint {
	return dbselectv1.Constraint_builder{Name: proto.String(name), Kind: kind.Enum(), Columns: columns, Definition: proto.String(name + " definition")}.Build()
}

func foreignKeyOf(name, column, schema, table, onDelete string) *dbselectv1.Constraint {
	c := constraintOf(name, dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY, column)
	c.SetReferencedSchema(schema)
	c.SetReferencedTable(table)
	c.SetReferencedColumns([]string{"id"})
	c.SetOnDelete(onDelete)
	return c
}

func checkOn(name, condition string) *dbselectv1.Constraint {
	c := constraintOf(name, dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK)
	c.SetCheck(condition)
	return c
}

func indexOn(name string, unique bool, definition string, columns ...string) *dbselectv1.Index {
	return dbselectv1.Index_builder{Name: proto.String(name), Unique: proto.Bool(unique), Method: proto.String("btree"), Columns: columns, Definition: proto.String(definition)}.Build()
}

func triggerOf(name, definition string, enabled bool) *dbselectv1.Trigger {
	return dbselectv1.Trigger_builder{Name: proto.String(name), Definition: proto.String(definition), Enabled: proto.Bool(enabled)}.Build()
}

func sequenceOf(name, dataType, increment, cache string) *dbselectv1.SequenceDetails {
	return dbselectv1.SequenceDetails_builder{
		Name: proto.String(name), DataType: proto.String(dataType), StartValue: proto.String("1"), Increment: proto.String(increment),
		MinValue: proto.String("1"), MaxValue: proto.String("9223372036854775807"), Cache: proto.String(cache),
	}.Build()
}

// testComparison is a SQL Server-like engine's: btree indexes, identities of either kind, and generated names.
var testComparison = Comparison{
	IndexMethod: "btree",
	Identity: func(identity string) (string, bool) {
		return "GENERATED " + strings.ToUpper(identity) + " AS IDENTITY", identity == "always" || identity == "by default"
	},
	Generated: func(name string) bool { return strings.HasPrefix(name, "UQ__") },
}

// shown is a difference as a test reads it: its id, its action, and whether it is applied and destructive.
func shown(d *dbselectv1.SchemaDifference) string {
	s := d.GetId() + " " + strings.ToLower(strings.TrimPrefix(d.GetAction().String(), "DIFFERENCE_ACTION_"))
	if !d.HasChange() {
		s += " by hand"
	}
	if d.GetDestructive() {
		s += " destructive"
	}
	return s
}

// schemas are a source schema "a" and a target "b": a table t of an id, a parent p, a view, and a sequence, each
// the same but for the schema it names, and what changes makes of them.
func schemas(change func(a, b *SchemaSnapshot)) (*SchemaSnapshot, *SchemaSnapshot) {
	side := func(schema string) *SchemaSnapshot {
		t := tableOf(schema, "t",
			columnOf("id", "integer", false, "nextval('"+schema+".t_id_seq'::regclass)"),
			columnOf("p", "integer", true, ""),
			columnOf("c", "integer", true, "0"),
		)
		t.SetPrimaryKey([]string{"id"})
		t.SetConstraints([]*dbselectv1.Constraint{
			constraintOf("t_pkey", dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, "id"),
			foreignKeyOf("t_p_fkey", "p", schema, "p", ""),
			checkOn("t_c_check", "c > 0"),
		})
		t.SetIndexes([]*dbselectv1.Index{
			indexOn("t_pkey", true, "", "id"),
			indexOn("t_c_idx", false, "CREATE INDEX t_c_idx ON "+schema+".t USING btree (c)", "c"),
		})
		t.SetTriggers([]*dbselectv1.Trigger{triggerOf("trg", "CREATE TRIGGER trg AFTER INSERT ON "+schema+".t FOR EACH ROW EXECUTE FUNCTION "+schema+".f()", true)})
		p := tableOf(schema, "p", columnOf("id", "integer", false, ""))
		p.SetPrimaryKey([]string{"id"})
		p.SetConstraints([]*dbselectv1.Constraint{constraintOf("p_pkey", dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, "id")})
		owned := sequenceOf("t_id_seq", "integer", "1", "1")
		owned.SetOwnedBy(schema + ".t.id")
		return &SchemaSnapshot{
			Schema:    schema,
			Relations: []*dbselectv1.RelationDetails{t, p, viewOf(schema, "v", "SELECT id FROM "+schema+".t")},
			Sequences: []*dbselectv1.SequenceDetails{owned, sequenceOf("s", "bigint", "1", "")},
		}
	}
	a, b := side("a"), side("b")
	if change != nil {
		change(a, b)
	}
	return a, b
}

func relationIn(s *SchemaSnapshot, name string) *dbselectv1.RelationDetails {
	for _, r := range s.Relations {
		if r.GetName() == name {
			return r
		}
	}
	return nil
}

func sequenceIn(s *SchemaSnapshot, name string) *dbselectv1.SequenceDetails {
	for _, seq := range s.Sequences {
		if seq.GetName() == name {
			return seq
		}
	}
	return nil
}

func columnIn(r *dbselectv1.RelationDetails, name string) *dbselectv1.ColumnDetails {
	for _, c := range r.GetColumns() {
		if c.GetName() == name {
			return c
		}
	}
	return nil
}

func differenceOf(t *testing.T, ds []*dbselectv1.SchemaDifference, id string) *dbselectv1.SchemaDifference {
	t.Helper()
	for _, d := range ds {
		if d.GetId() == id {
			return d
		}
	}
	t.Fatalf("no difference %s", id)
	return nil
}

func TestCompare(t *testing.T) {
	tests := map[string]struct {
		change func(a, b *SchemaSnapshot)
		want   []string
		check  func(t *testing.T, ds []*dbselectv1.SchemaDifference)
	}{
		"one schema under another's name, its white space and generated names apart": {
			change: func(a, b *SchemaSnapshot) {
				relationIn(b, "v").SetViewQuery("SELECT id\n  FROM   b.t")
				relationIn(a, "t").SetConstraints(append(relationIn(a, "t").GetConstraints(), constraintOf("UQ__t__3213E83F", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, "c")))
				relationIn(b, "t").SetConstraints(append(relationIn(b, "t").GetConstraints(), constraintOf("UQ__t__9A2B11C4", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, "c")))
				checkOf := relationIn(b, "t").GetConstraints()[2]
				checkOf.SetCheck("c  >  0")
			},
		},
		"a check whose columns the two catalogs list in another order": {
			change: func(a, b *SchemaSnapshot) {
				relationIn(a, "t").GetConstraints()[2].SetColumns([]string{"c", "id"})
				relationIn(b, "t").GetConstraints()[2].SetColumns([]string{"id", "c"})
			},
		},
		"a table the target lacks, made with what it holds": {
			change: func(a, _ *SchemaSnapshot) {
				id := columnOf("id", "integer", false, "")
				id.SetIdentity("always")
				id.SetComment("the key")
				generated := columnOf("shout", "text", true, "")
				generated.SetGenerated("upper(name)")
				n := tableOf("a", "n", id, columnOf("name", "text", false, "'x'"), columnOf("t_id", "integer", true, ""), generated)
				n.SetPrimaryKey([]string{"id"})
				n.SetComment("new")
				n.SetConstraints([]*dbselectv1.Constraint{
					constraintOf("n_pkey", dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, "id"),
					constraintOf("n_name_key", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, "name"),
					foreignKeyOf("n_t_fkey", "t_id", "a", "t", "cascade"),
					checkOn("n_check", "length(name) > 0"),
					constraintOf("UQ__n__AB12CD34", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, "t_id"),
				})
				n.SetIndexes([]*dbselectv1.Index{
					indexOn("n_pkey", true, "", "id"),
					indexOn("n_name_key", true, "", "name"),
					indexOn("UQ__n__AB12CD34x", true, "", "t_id"),
					indexOn("n_lower", false, "CREATE INDEX n_lower ON a.n USING btree (lower(name))", "lower(name)"),
					indexOn("n_t_idx", false, "CREATE INDEX n_t_idx ON a.n USING btree (t_id)", `"t_id"`),
				})
				n.SetTriggers([]*dbselectv1.Trigger{triggerOf("n_trg", "CREATE TRIGGER n_trg BEFORE INSERT ON a.n FOR EACH ROW EXECUTE FUNCTION a.f()", false)})
				a.Relations = append(a.Relations, n)
			},
			want: []string{"table:n add", "table:n/column:shout add by hand", "table:n/index:n_lower add by hand"},
			check: func(t *testing.T, ds []*dbselectv1.SchemaDifference) {
				create := differenceOf(t, ds, "table:n").GetChange().GetCreateTable()
				var columns []string
				for _, c := range create.GetTable().GetColumns() {
					columns = append(columns, fmt.Sprintf("%s %s %v %s", c.GetName(), c.GetDataType(), c.GetNullable(), c.GetDefaultValue()))
				}
				if want := []string{"id integer GENERATED ALWAYS AS IDENTITY false ", "name text false 'x'", "t_id integer true "}; !slices.Equal(columns, want) {
					t.Errorf("columns = %q", columns)
				}
				if !slices.Equal(create.GetTable().GetPrimaryKey(), []string{"id"}) {
					t.Errorf("primary key = %v", create.GetTable().GetPrimaryKey())
				}
				var then []string
				for _, c := range create.GetThen() {
					switch c.WhichChange() {
					case dbselectv1.TableChange_AddConstraint_case:
						spec := c.GetAddConstraint()
						shown := fmt.Sprintf("constraint %q %v", spec.GetName(), spec.GetColumns())
						if spec.GetReferencedTable() != "" {
							shown += fmt.Sprintf(" to %s.%s on delete %q", spec.GetReferencedSchema(), spec.GetReferencedTable(), spec.GetOnDelete())
						}
						if spec.GetCheck() != "" {
							shown += " check " + spec.GetCheck()
						}
						then = append(then, shown)
					case dbselectv1.TableChange_AddIndex_case:
						then = append(then, fmt.Sprintf("index %s %v", c.GetAddIndex().GetName(), c.GetAddIndex().GetColumns()))
					case dbselectv1.TableChange_SetComment_case:
						then = append(then, "comment "+c.GetSetComment())
					case dbselectv1.TableChange_SetColumnComment_case:
						then = append(then, "comment on "+c.GetSetColumnComment().GetName())
					case dbselectv1.TableChange_AddTrigger_case:
						then = append(then, c.GetAddTrigger())
					case dbselectv1.TableChange_SetTriggerEnabled_case:
						then = append(then, fmt.Sprintf("enabled %v", c.GetSetTriggerEnabled().GetEnabled()))
					}
				}
				want := []string{
					`constraint "n_name_key" [name]`,
					`constraint "n_t_fkey" [t_id] to b.t on delete "CASCADE"`,
					`constraint "n_check" [] check length(name) > 0`,
					`constraint "" [t_id]`,
					"index n_t_idx [t_id]",
					"comment new",
					"comment on id",
					"CREATE TRIGGER n_trg BEFORE INSERT ON b.n FOR EACH ROW EXECUTE FUNCTION b.f()",
					"enabled false",
				}
				if !slices.Equal(then, want) {
					t.Errorf("then = %q", then)
				}
			},
		},
		"a table the source lacks is dropped": {
			change: func(_, b *SchemaSnapshot) {
				b.Relations = append(b.Relations, tableOf("b", "old", columnOf("x", "text", true, "")))
			},
			want: []string{"table:old drop destructive"},
		},
		"a partitioned table, whose drop would take its partitions": {
			change: func(a, b *SchemaSnapshot) {
				parted := func(schema, name string) *dbselectv1.RelationDetails {
					r := tableOf(schema, name, columnOf("id", "integer", false, ""))
					r.SetKind(dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE)
					return r
				}
				a.Relations = append(a.Relations, tableOf("a", "ev_1", columnOf("id", "integer", false, "")), tableOf("a", "plain", columnOf("id", "integer", false, "")))
				b.Relations = append(b.Relations, parted("b", "ev"), tableOf("b", "ev_1", columnOf("id", "integer", false, "")), parted("b", "plain"))
			},
			want: []string{"table:plain/kind change by hand", "table:ev drop by hand destructive"},
		},
		"columns by name": {
			change: func(a, b *SchemaSnapshot) {
				at, bt := relationIn(a, "t"), relationIn(b, "t")
				at.SetColumns(append(at.GetColumns(), columnOf("email", "varchar(100)", true, "'none'")))
				bt.SetColumns(append(bt.GetColumns(), columnOf("gone", "text", true, "")))
				columnIn(at, "c").SetDataType("bigint")
				columnIn(at, "p").SetNullable(false)
				columnIn(at, "p").SetDefaultValue("1")
				columnIn(at, "p").SetComment("the parent")
				columnIn(at, "id").SetIdentity("by default")
			},
			want: []string{
				"table:t/column:c change destructive",
				"table:t/column:email add",
				"table:t/column:id change by hand",
				"table:t/column:p change",
				"table:t/comment:p add",
				"table:t/column:gone drop destructive",
				// The source's t_id_seq is its identity's, made with its table; the target's is its own.
				"sequence:t_id_seq drop destructive",
			},
			check: func(t *testing.T, ds []*dbselectv1.SchemaDifference) {
				p := differenceOf(t, ds, "table:t/column:p").GetChange().GetAlterTable().GetChanges()[0].GetAlterColumn()
				if p.HasDataType() || !p.HasNullable() || p.GetNullable() || p.GetDefaultValue() != "1" {
					t.Errorf("p's change = %v", p)
				}
				if c := differenceOf(t, ds, "table:t/column:c").GetChange().GetAlterTable().GetChanges()[0].GetAlterColumn(); c.GetDataType() != "bigint" || c.HasNullable() || c.HasDefaultValue() {
					t.Errorf("c's change = %v", c)
				}
				if d := differenceOf(t, ds, "table:t/column:id"); d.GetReason() == "" {
					t.Errorf("id's change has no reason: %v", d)
				}
			},
		},
		"keys, checks, and indexes by what they are": {
			change: func(a, b *SchemaSnapshot) {
				at, bt := relationIn(a, "t"), relationIn(b, "t")
				at.SetConstraints(append(at.GetConstraints(), constraintOf("t_c_unique", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, "c")))
				bt.SetConstraints(append(bt.GetConstraints(), constraintOf("t_c_key", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, "c")))
				at.GetConstraints()[1].SetOnDelete("SET NULL")
				at.GetConstraints()[2].SetCheck("c >= 0")
				at.SetIndexes([]*dbselectv1.Index{
					indexOn("t_pkey", true, "", "id"),
					indexOn("t_c_index", false, "CREATE INDEX t_c_index ON a.t USING btree (c)", "c"),
					indexOn("t_p_idx", false, "CREATE INDEX t_p_idx ON a.t USING btree (p, c)", "p", "c"),
					indexOn("t_part", false, "CREATE INDEX t_part ON a.t USING btree (p) WHERE (p > 0)", "p"),
				})
				bt.SetIndexes(append(bt.GetIndexes(), indexOn("t_p_idx", false, "CREATE INDEX t_p_idx ON b.t USING btree (p)", "p")))
			},
			want: []string{
				"table:t/foreign-key:t_p_fkey change",
				"table:t/check:t_c_check change",
				"table:t/index:t_p_idx change",
				"table:t/index:t_c_idx>t_c_index rename",
				"table:t/index:t_part add by hand",
				"table:t/key:t_c_key>t_c_unique rename",
			},
			check: func(t *testing.T, ds []*dbselectv1.SchemaDifference) {
				fk := differenceOf(t, ds, "table:t/foreign-key:t_p_fkey").GetChange().GetAlterTable().GetChanges()
				if len(fk) != 2 || fk[0].GetDropConstraint().GetName() != "t_p_fkey" || fk[1].GetAddConstraint().GetOnDelete() != "SET NULL" || fk[1].GetAddConstraint().GetReferencedSchema() != "b" {
					t.Errorf("the foreign key's change = %v", fk)
				}
				rename := differenceOf(t, ds, "table:t/key:t_c_key>t_c_unique").GetChange().GetAlterTable().GetChanges()[0].GetRenameConstraint()
				if rename.GetName() != "t_c_key" || rename.GetNewName() != "t_c_unique" {
					t.Errorf("the rename = %v", rename)
				}
			},
		},
		"views in the order their queries name them": {
			change: func(a, b *SchemaSnapshot) {
				a.Relations = append(a.Relations, viewOf("a", "a_top", "SELECT * FROM a.b_base"), viewOf("a", "b_base", "SELECT id FROM a.t"))
				b.Relations = append(b.Relations, viewOf("b", "z_dep", "SELECT * FROM b.y_base"), viewOf("b", "y_base", "SELECT id FROM b.t"))
				relationIn(a, "v").SetViewQuery("SELECT id FROM a.t WHERE id > 1")
				relationIn(a, "v").SetComment("ones")
			},
			want: []string{
				"view:z_dep drop destructive",
				"view:y_base drop destructive",
				"view:b_base add",
				"view:a_top add",
				"view:v/query change",
				"view:v/comment add",
			},
			check: func(t *testing.T, ds []*dbselectv1.SchemaDifference) {
				if q := differenceOf(t, ds, "view:v/query").GetChange().GetAlterTable().GetChanges()[0].GetSetViewQuery(); q != "SELECT id FROM b.t WHERE id > 1" {
					t.Errorf("the query = %q", q)
				}
			},
		},
		"sequences by name, but an identity's": {
			change: func(a, b *SchemaSnapshot) {
				sequenceIn(a, "s").SetIncrement("5")
				sequenceIn(a, "s").SetCache("20")
				sequenceIn(a, "s").SetStartValue("100")
				sequenceIn(a, "t_id_seq").SetIncrement("2")
				columnIn(relationIn(a, "t"), "id").SetIdentity("always")
				columnIn(relationIn(b, "t"), "id").SetIdentity("always")
				a.Sequences = append(a.Sequences, sequenceOf("added", "bigint", "1", ""), sequenceOf("retyped", "integer", "1", ""))
				b.Sequences = append(b.Sequences, sequenceOf("dropped", "bigint", "1", ""), sequenceOf("retyped", "bigint", "1", ""))
			},
			want: []string{
				"sequence:added add",
				"sequence:retyped change by hand",
				"sequence:s change",
				"sequence:s/start change by hand",
				"sequence:dropped drop destructive",
			},
			check: func(t *testing.T, ds []*dbselectv1.SchemaDifference) {
				c := differenceOf(t, ds, "sequence:s").GetChange().GetAlterSequence().GetChange()
				if c.GetIncrement() != "5" || c.GetCache() != "20" || c.HasMinValue() || c.HasMaxValue() || c.HasCycle() {
					t.Errorf("the change = %v", c)
				}
			},
		},
		"triggers and comments": {
			change: func(a, b *SchemaSnapshot) {
				at, bt := relationIn(a, "t"), relationIn(b, "t")
				at.GetTriggers()[0].SetDefinition("CREATE TRIGGER trg BEFORE INSERT ON a.t FOR EACH ROW EXECUTE FUNCTION a.f()")
				at.SetTriggers(append(at.GetTriggers(), triggerOf("off", "CREATE TRIGGER off AFTER DELETE ON a.t FOR EACH ROW EXECUTE FUNCTION a.f()", false)))
				bt.SetTriggers(append(bt.GetTriggers(), triggerOf("off", "CREATE TRIGGER off AFTER DELETE ON b.t FOR EACH ROW EXECUTE FUNCTION b.f()", true)))
				bt.SetTriggers(append(bt.GetTriggers(), triggerOf("gone", "CREATE TRIGGER gone AFTER DELETE ON b.t FOR EACH ROW EXECUTE FUNCTION b.f()", true)))
				bt.SetComment("was")
			},
			want: []string{
				"table:t/trigger:gone drop destructive",
				"table:t/comment drop destructive",
				"table:t/trigger:off change",
				"table:t/trigger:trg change",
			},
			check: func(t *testing.T, ds []*dbselectv1.SchemaDifference) {
				r := differenceOf(t, ds, "table:t/trigger:trg").GetChange().GetAlterTable().GetChanges()[0].GetReplaceTrigger()
				if r.GetName() != "trg" || !strings.Contains(r.GetDefinition(), "ON b.t") || !strings.Contains(r.GetDefinition(), "b.f()") {
					t.Errorf("the replacement = %v", r)
				}
				if e := differenceOf(t, ds, "table:t/trigger:off").GetChange().GetAlterTable().GetChanges()[0].GetSetTriggerEnabled(); e.GetEnabled() {
					t.Errorf("off is enabled: %v", e)
				}
			},
		},
		"columns an index and a key only hold": {
			change: func(a, b *SchemaSnapshot) {
				holding := func(name, definition string, include ...string) *dbselectv1.Index {
					i := indexOn(name, false, definition, "c")
					i.SetInclude(include)
					return i
				}
				of := func(definition string) *dbselectv1.Constraint {
					c := constraintOf("t_held", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, "c")
					c.SetDefinition(definition)
					return c
				}
				s, t := relationIn(a, "t"), relationIn(b, "t")
				s.SetIndexes(append(s.GetIndexes(), holding("t_holds", "s", "id", "name"), holding("t_alike", "s", "name", "id", "c")))
				t.SetIndexes(append(t.GetIndexes(), holding("t_holds", "t"), holding("t_alike", "t", "c", "id", "name")))
				s.SetConstraints(append(s.GetConstraints(), of("UNIQUE (c) INCLUDE (id)")))
				t.SetConstraints(append(t.GetConstraints(), of("UNIQUE (c)")))
			},
			want: []string{"table:t/index:t_holds change", "table:t/key:t_held change by hand"},
			check: func(t *testing.T, ds []*dbselectv1.SchemaDifference) {
				add := differenceOf(t, ds, "table:t/index:t_holds").GetChange().GetAlterTable().GetChanges()[1].GetAddIndex()
				if want := []string{"id", "name"}; !slices.Equal(add.GetInclude(), want) || !slices.Equal(add.GetColumns(), []string{"c"}) {
					t.Errorf("the index is made on %v, including %v", add.GetColumns(), add.GetInclude())
				}
			},
		},
		"a table the login may not read all of": {
			change: func(a, b *SchemaSnapshot) {
				relationIn(a, "t").SetUnreadable("Not its checks.")
				relationIn(a, "t").SetConstraints(nil)
				n := tableOf("a", "n", columnOf("id", "integer", false, ""))
				n.SetUnreadable("Not its defaults.")
				a.Relations = append(a.Relations, n)
			},
			want: []string{"table:n add by hand", "table:t change by hand"},
			check: func(t *testing.T, ds []*dbselectv1.SchemaDifference) {
				if d := differenceOf(t, ds, "table:t"); d.GetReason() != "it is not compared. Not its checks." {
					t.Errorf("reason %q", d.GetReason())
				}
			},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			source, target := schemas(tt.change)
			ds := Compare(source, target, testComparison)
			got := make([]string, len(ds))
			for i, d := range ds {
				got[i] = shown(d)
				if !d.HasChange() && d.GetReason() == "" {
					t.Errorf("%s has neither a change nor a reason", d.GetId())
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q\nwant %q", got, tt.want)
			}
			if tt.check != nil {
				tt.check(t, ds)
			}
		})
	}
}

func TestRequalify(t *testing.T) {
	tests := map[string]struct {
		text, from, to string
		written, read  string
		// syntax is PostgreSQL's where it is not set.
		syntax sqlsplit.Syntax
	}{
		"bare, in any case": {
			text: "SELECT x FROM Src.t JOIN src.u ON src.u.id = t.id", from: "src", to: "tgt",
			written: "SELECT x FROM tgt.t JOIN tgt.u ON tgt.u.id = t.id", read: "SELECT x FROM t JOIN u ON u.id = t.id",
		},
		"in each engine's quotes": {
			text: "\"src\".a, `src`.b, [src].c", from: "src", to: "tgt",
			written: "\"tgt\".a, `tgt`.b, [tgt].c", read: "a, b, c",
		},
		"a longer name that ends in the schema's": {
			text: "mysrc.t, src_old.t, x.src.t", from: "src", to: "tgt",
			written: "mysrc.t, src_old.t, x.src.t", read: "mysrc.t, src_old.t, x.src.t",
		},
		"in a literal": {
			text: "nextval('src.seq'::regclass)", from: "src", to: "tgt",
			written: "nextval('tgt.seq'::regclass)", read: "nextval('seq'::regclass)",
		},
		"in a literal cast twice": {
			text: "nextval(('src.seq'::text)::regclass) + f(CAST('src.seq' AS regclass))", from: "src", to: "tgt",
			written: "nextval(('tgt.seq'::text)::regclass) + f(CAST('tgt.seq' AS regclass))", read: "nextval(('seq'::text)::regclass) + f(CAST('seq' AS regclass))",
		},
		"an address in a literal": {
			text: "src.f('https://src.example.com/'::text, 'src.example.com')", from: "src", to: "tgt",
			written: "tgt.f('https://src.example.com/'::text, 'src.example.com')", read: "f('https://src.example.com/'::text, 'src.example.com')",
		},
		"an address in MySQL's literal": {
			text: "concat(_utf8mb4'https://src.example.com/', \"src.example.com\", `src`.`f`())", from: "src", to: "tgt", syntax: sqlsplit.MySQL,
			written: "concat(_utf8mb4'https://src.example.com/', \"src.example.com\", `tgt`.`f`())", read: "concat(_utf8mb4'https://src.example.com/', \"src.example.com\", `f`())",
		},
		"a routine's body": {
			text: "CREATE FUNCTION src.f() RETURNS text AS $body$ SELECT 'see src.example.com' FROM src.t $body$", from: "src", to: "tgt",
			written: "CREATE FUNCTION tgt.f() RETURNS text AS $body$ SELECT 'see src.example.com' FROM tgt.t $body$",
			read:    "CREATE FUNCTION f() RETURNS text AS $body$ SELECT 'see src.example.com' FROM t $body$",
		},
		"SQL a routine puts together": {
			text: "CREATE PROCEDURE src.p AS EXEC sp_executesql N'DELETE FROM src.t WHERE url = ''https://src.example.com''' PRINT OBJECT_ID(N'src.t')", from: "src", to: "tgt", syntax: sqlsplit.TSQL,
			written: "CREATE PROCEDURE tgt.p AS EXEC sp_executesql N'DELETE FROM tgt.t WHERE url = ''https://src.example.com''' PRINT OBJECT_ID(N'tgt.t')",
			read:    "CREATE PROCEDURE p AS EXEC sp_executesql N'DELETE FROM t WHERE url = ''https://src.example.com''' PRINT OBJECT_ID(N't')",
		},
		"SQL in each of Oracle's quotes": {
			text: "CREATE PROCEDURE p AS BEGIN EXECUTE IMMEDIATE q'[delete from src.t where a = 'src.b']' || 'src.c'; END;", from: "src", to: "tgt", syntax: sqlsplit.Oracle,
			written: "CREATE PROCEDURE p AS BEGIN EXECUTE IMMEDIATE q'[delete from tgt.t where a = 'src.b']' || 'src.c'; END;",
			read:    "CREATE PROCEDURE p AS BEGIN EXECUTE IMMEDIATE q'[delete from t where a = 'src.b']' || 'src.c'; END;",
		},
		"SQL with a backslash before a quote": {
			text: `CREATE PROCEDURE p() BEGIN SET @s = 'DELETE FROM src.t WHERE a = \'b\''; END`, from: "src", to: "tgt", syntax: sqlsplit.MySQL,
			written: `CREATE PROCEDURE p() BEGIN SET @s = 'DELETE FROM tgt.t WHERE a = \'b\''; END`, read: `CREATE PROCEDURE p() BEGIN SET @s = 'DELETE FROM t WHERE a = \'b\''; END`,
		},
		"strings that do not end": {
			text: "CREATE FUNCTION f() AS $$ 'src.t", from: "src", to: "tgt",
			written: "CREATE FUNCTION f() AS $$ 'src.t", read: "CREATE FUNCTION f() AS $$ 'src.t",
		},
		"a default that reads as SQL": {
			text: "'Update to src.example.com'", from: "src", to: "tgt",
			written: "'Update to src.example.com'", read: "'Update to src.example.com'",
		},
		"a target's name that needs quotes": {
			text: "src.t", from: "src", to: "my schema",
			written: `"my schema".t`, read: "t",
		},
		"one name on both sides": {
			text: "main.t", from: "main", to: "main",
			written: "main.t", read: "t",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.syntax == (sqlsplit.Syntax{}) {
				tt.syntax = sqlsplit.PostgreSQL
			}
			k := &comparer{c: Comparison{Syntax: tt.syntax}, from: tt.from, to: tt.to, fromQualified: qualifier(tt.from), toQualified: qualifier(tt.to)}
			if got := k.write(tt.text); got != tt.written {
				t.Errorf("written %q, want %q", got, tt.written)
			}
			if got := k.read(tt.text, true); got != tt.read {
				t.Errorf("read %q, want %q", got, tt.read)
			}
		})
	}
}

// recording is a SchemaComparer whose plans name what they plan: each PlanAlter call one statement for the call and
// one a change. With unrenamed it renames nothing, and its relation is the one Relation reads.
type recording struct {
	everything
	comparison Comparison
	unrenamed  bool
	relation   *dbselectv1.RelationDetails
}

func (recording) AltersComments()   {}
func (recording) AltersViews()      {}
func (recording) AltersTriggers()   {}
func (recording) DisablesTriggers() {}

func (r recording) Comparison() Comparison { return r.comparison }

func (r recording) Relation(context.Context, string, string) (*dbselectv1.RelationDetails, error) {
	return r.relation, nil
}

func (r recording) PlanAlter(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]Statement, error) {
	call := "alter " + name
	if _, _, ok := Planned(ctx, schema, name); ok {
		call += " (planned)"
	}
	stmts := []Statement{DDL(call)}
	for _, c := range changes {
		if r.unrenamed && (c.HasRenameIndex() || c.HasRenameConstraint()) {
			return nil, unsupported("renaming")
		}
		stmts = append(stmts, DDL("  "+fmt.Sprint(c.WhichChange())))
	}
	return stmts, nil
}

func (recording) PlanCreate(_, name string, _ *dbselectv1.TableSpec) ([]Statement, error) {
	return []Statement{DDL("create " + name)}, nil
}

func (recording) PlanDrop(_, name string) ([]Statement, error) {
	return []Statement{DDL("drop " + name)}, nil
}

func (recording) PlanCreateView(_ string, view *dbselectv1.NewView) ([]Statement, error) {
	return []Statement{DDL("create view " + view.GetName())}, nil
}

func (recording) PlanDropView(_, name string) ([]Statement, error) {
	return []Statement{DDL("drop view " + name)}, nil
}

func (recording) PlanCreateSequence(_, name string, _ *dbselectv1.SequenceDetails) ([]Statement, error) {
	return []Statement{DDL("create sequence " + name)}, nil
}

func (recording) PlanDropSequence(_, name string) ([]Statement, error) {
	return []Statement{DDL("drop sequence " + name)}, nil
}

func TestPlanSchema(t *testing.T) {
	tc := func(b dbselectv1.TableChange_builder) *dbselectv1.TableChange { return b.Build() }
	foreignKey := dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum()
	unique := dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum()
	alter := func(table string, changes ...*dbselectv1.TableChange) *dbselectv1.SchemaChange {
		return alterTable(table, changes...)
	}
	// changes come in the order of no phase.
	changes := []*dbselectv1.SchemaChange{
		dbselectv1.SchemaChange_builder{DropTable: proto.String("old")}.Build(),
		alter("t",
			tc(dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Kind: foreignKey}.Build()}),
			tc(dbselectv1.TableChange_builder{DropColumn: proto.String("gone")}),
			tc(dbselectv1.TableChange_builder{SetComment: proto.String("c")}),
			tc(dbselectv1.TableChange_builder{AddColumn: column("new", "int", true, "")}),
			tc(dbselectv1.TableChange_builder{ReplaceTrigger: dbselectv1.TriggerReplacement_builder{Name: proto.String("trg"), Definition: proto.String("CREATE TRIGGER trg")}.Build()}),
			tc(dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String("t_fk"), Kind: foreignKey}.Build()}),
		),
		dbselectv1.SchemaChange_builder{CreateTable: dbselectv1.NewTable_builder{Name: proto.String("n"), Then: []*dbselectv1.TableChange{
			tc(dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Kind: foreignKey}.Build()}),
			tc(dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Columns: []string{"a"}}.Build()}),
		}}.Build()}.Build(),
		alter("u", tc(dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String("u_key"), Kind: unique}.Build()})),
		dbselectv1.SchemaChange_builder{CreateView: dbselectv1.NewView_builder{Name: proto.String("v"), Query: proto.String("SELECT 1")}.Build()}.Build(),
		alter("v", tc(dbselectv1.TableChange_builder{SetComment: proto.String("of v")})),
		dbselectv1.SchemaChange_builder{DropView: proto.String("w")}.Build(),
		dbselectv1.SchemaChange_builder{CreateSequence: dbselectv1.NewSequence_builder{Name: proto.String("s")}.Build()}.Build(),
		alter("x", tc(dbselectv1.TableChange_builder{SetViewQuery: proto.String("SELECT 2")})),
	}
	renaming := []*dbselectv1.SchemaChange{alter("t",
		tc(dbselectv1.TableChange_builder{RenameIndex: dbselectv1.RenameObject_builder{Name: proto.String("t_old"), NewName: proto.String("t_new")}.Build()}),
	)}
	indexed := tableOf("s", "t", columnOf("a", "int", true, ""))
	indexed.SetIndexes([]*dbselectv1.Index{indexOn("t_old", true, "", "a")})

	tests := map[string]struct {
		db      recording
		changes []*dbselectv1.SchemaChange
		want    []string
	}{
		"in phase order, each table's of a kind together": {
			db:      recording{comparison: Comparison{}},
			changes: changes,
			want: []string{
				"alter t", "  drop_constraint",
				"drop view w",
				"alter u", "  drop_constraint",
				"create sequence s",
				"create n",
				"alter t", "  add_column", "  set_comment",
				"alter n (planned)", "  add_index",
				"alter t", "  add_constraint",
				"alter n (planned)", "  add_constraint",
				"create view v",
				"alter x", "  set_view_query",
				"alter v (planned)", "  set_comment",
				"alter t", "  replace_trigger", "  drop_column",
				"drop old",
			},
		},
		"on a Whole engine, each table's in one call after its views": {
			db:      recording{comparison: Comparison{Whole: true}},
			changes: changes,
			want: []string{
				"drop view w",
				"create sequence s",
				"create n",
				"create view v",
				"alter x", "  set_view_query",
				"alter t", "  drop_constraint", "  drop_trigger", "  add_column", "  add_constraint", "  set_comment", "  add_trigger", "  drop_column",
				"alter u", "  drop_constraint",
				"alter n (planned)", "  add_index", "  add_constraint",
				"alter v (planned)", "  set_comment",
				"drop old",
			},
		},
		"a rename the engine makes": {
			db:      recording{},
			changes: renaming,
			want:    []string{"alter t", "  rename_index"},
		},
		"a rename the engine cannot make, a drop and an add": {
			db:      recording{comparison: Comparison{IndexMethod: "btree"}, unrenamed: true, relation: indexed},
			changes: renaming,
			want:    []string{"alter t", "  drop_index", "alter t", "  add_index"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			stmts, err := PlanSchema(t.Context(), tt.db, "s", tt.changes)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, len(stmts))
			for i, st := range stmts {
				got[i] = st.SQL
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q\nwant %q", got, tt.want)
			}
		})
	}

	t.Run("a change the engine lacks the capability for", func(t *testing.T) {
		_, err := PlanSchema(t.Context(), recording{}, "s", []*dbselectv1.SchemaChange{alter("t",
			tc(dbselectv1.TableChange_builder{RenameTable: proto.String("x")}),
		)})
		if err == nil || !strings.Contains(err.Error(), "renaming a table") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("an engine that compares no schemas", func(t *testing.T) {
		if _, err := PlanSchema(t.Context(), core{}, "s", changes); err == nil {
			t.Error("planned")
		}
	})
}

func TestCreateSequence(t *testing.T) {
	words := SequenceWords{NoMin: "NOMINVALUE", NoMax: "NOMAXVALUE", NoCache: "NOCACHE", NoCycle: "NOCYCLE"}
	tests := map[string]struct {
		sequence *dbselectv1.SequenceDetails
		typed    bool
		want     string
		wantErr  bool
	}{
		"every setting, typed": {
			sequence: sequenceOf("s", "bigint", "5", "20"),
			typed:    true,
			want:     "CREATE SEQUENCE s AS bigint START WITH 1 INCREMENT BY 5 MINVALUE 1 MAXVALUE 9223372036854775807 NOCYCLE CACHE 20",
		},
		"defaults where empty, untyped": {
			sequence: dbselectv1.SequenceDetails_builder{DataType: proto.String("NUMBER"), Increment: proto.String("1"), Cache: proto.String("1"), Cycle: proto.Bool(true)}.Build(),
			want:     "CREATE SEQUENCE s INCREMENT BY 1 NOMINVALUE NOMAXVALUE CYCLE NOCACHE",
		},
		"the server's own cache": {
			sequence: dbselectv1.SequenceDetails_builder{Increment: proto.String("1"), Cache: proto.String("default")}.Build(),
			want:     "CREATE SEQUENCE s INCREMENT BY 1 NOMINVALUE NOMAXVALUE NOCYCLE CACHE",
		},
		"a number that is not one": {
			sequence: dbselectv1.SequenceDetails_builder{Increment: proto.String("1; DROP TABLE t")}.Build(),
			wantErr:  true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			st, err := CreateSequence("s", tt.sequence, words, tt.typed)
			if tt.wantErr {
				if err == nil {
					t.Errorf("planned %q", st.SQL)
				}
				return
			}
			if err != nil || st.SQL != tt.want {
				t.Errorf("got %q, %v", st.SQL, err)
			}
		})
	}
}

// TestReadKeepsStrings compares text by its words, and by every character of its strings.
func TestReadKeepsStrings(t *testing.T) {
	k := &comparer{c: Comparison{Syntax: sqlsplit.PostgreSQL}, from: "a", to: "b", fromQualified: qualifier("a"), toQualified: qualifier("b")}
	for name, tt := range map[string]struct {
		source, target string
		alike          bool
	}{
		"white space between words":     {"SELECT  x\nFROM a.t", "SELECT x FROM b.t", true},
		"white space in a string":       {"SELECT 'x  y' FROM a.t", "SELECT 'x y' FROM b.t", false},
		"a line in a string":            {"SELECT 'x\ny'", "SELECT 'x y'", false},
		"the same string, apart":        {"SELECT  'x  y'", "SELECT 'x  y'", true},
		"white space in a quoted name":  {`SELECT "x  y"`, `SELECT "x y"`, false},
		"white space in a comment":      {"SELECT 1 /* it's  one */", "SELECT 1 /* it's one */", true},
		"white space alone in a string": {"' '", "''", false},
		"code after a comment's line":   {"SELECT 1 -- one\nWHERE false", "SELECT 1 -- one WHERE false", false},
		"code after a comment":          {"SELECT 1 /* one */\nWHERE false", "SELECT 1 /* one */ WHERE false", true},
		"a comment alone at the end":    {"SELECT 1 -- one\n", "SELECT 1 -- one", true},
	} {
		t.Run(name, func(t *testing.T) {
			if alike := k.read(tt.source, true) == k.read(tt.target, false); alike != tt.alike {
				t.Errorf("alike: %v", alike)
			}
		})
	}
}

// TestCompareUnread has a view and a trigger whose text neither side shows, such as an encrypted one's: they are not alike
// for that.
func TestCompareUnread(t *testing.T) {
	source, target := schemas(func(a, b *SchemaSnapshot) {
		for schema, side := range map[string]*SchemaSnapshot{"a": a, "b": b} {
			side.Live = true
			side.Relations = append(side.Relations, viewOf(schema, "hidden", ""))
			side.Relations[0].SetTriggers([]*dbselectv1.Trigger{triggerOf("dark", "", true)})
		}
	})
	var got []string
	for _, d := range Compare(source, target, testComparison) {
		got = append(got, shown(d)+": "+d.GetReason())
	}
	want := []string{
		"view:hidden/query change by hand: " + byHandUnread,
		"table:" + source.Relations[0].GetName() + "/trigger:dark change by hand: " + byHandUnread,
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
