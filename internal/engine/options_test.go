package engine

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func choice(id, label string, keyRequired, noColumnDefaults bool) *dbselectv1.Choice {
	return dbselectv1.Choice_builder{
		Id:               proto.String(id),
		Label:            proto.String(label),
		KeyRequired:      proto.Bool(keyRequired),
		NoColumnDefaults: proto.Bool(noColumnDefaults),
	}.Build()
}

func choiceOption(id, label string, choices ...*dbselectv1.Choice) *dbselectv1.CreateOption {
	return dbselectv1.CreateOption_builder{
		Id:     proto.String(id),
		Label:  proto.String(label),
		Choice: dbselectv1.ChoiceOption_builder{Choices: choices}.Build(),
	}.Build()
}

func shownWhen(o *dbselectv1.CreateOption, option string, choices ...string) *dbselectv1.CreateOption {
	o.SetShownWhen(dbselectv1.OptionCondition_builder{OptionId: proto.String(option), ChoiceIds: choices}.Build())
	return o
}

// declaredOptions are an engine's create options of each kind: a choice whose choices hold a table to rules, columns
// shown for one of them, and text with suggestions.
func declaredOptions() []*dbselectv1.CreateOption {
	return []*dbselectv1.CreateOption{
		choiceOption("stored_as", "Stored as",
			choice("plain", "Plain", false, true),
			choice("keyed", "Keyed", true, false),
			choice("columnar", "Columnar", false, false),
		),
		shownWhen(dbselectv1.CreateOption_builder{
			Id:      proto.String("hash_by"),
			Label:   proto.String("Hash partitions"),
			Columns: dbselectv1.ColumnsOption_builder{Max: proto.Uint32(2)}.Build(),
		}.Build(), "stored_as", "keyed"),
		dbselectv1.CreateOption_builder{
			Id:    proto.String("order_by"),
			Label: proto.String("Order by"),
			Text:  dbselectv1.TextOption_builder{Placeholder: proto.String("tuple()"), Suggestions: []string{"id"}}.Build(),
		}.Build(),
	}
}

func chose(id, choice string) *dbselectv1.CreateOptionValue {
	return dbselectv1.CreateOptionValue_builder{OptionId: proto.String(id), Choice: proto.String(choice)}.Build()
}

func texted(id, text string) *dbselectv1.CreateOptionValue {
	return dbselectv1.CreateOptionValue_builder{OptionId: proto.String(id), Text: proto.String(text)}.Build()
}

func picked(id string, names ...string) *dbselectv1.CreateOptionValue {
	return dbselectv1.CreateOptionValue_builder{OptionId: proto.String(id), Columns: dbselectv1.ColumnList_builder{Names: names}.Build()}.Build()
}

func TestCheckOptions(t *testing.T) {
	plain := []*dbselectv1.ColumnSpec{column("id", "BIGINT", false, ""), column("label", "STRING", true, " ")}
	defaulted := []*dbselectv1.ColumnSpec{column("id", "BIGINT", false, ""), column("note", "STRING", true, "'none'")}
	tests := map[string]struct {
		declared []*dbselectv1.CreateOption
		columns  []*dbselectv1.ColumnSpec
		key      []string
		options  []*dbselectv1.CreateOptionValue
		wantErr  string
	}{
		"nothing set, the first choice's rules held":    {columns: plain},
		"the first choice, a column with a default":     {columns: defaulted, wantErr: "Stored as Plain takes no column default, and note has one"},
		"a choice that takes defaults":                  {columns: defaulted, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "columnar")}},
		"a choice that needs a key, with one":           {columns: plain, key: []string{"id"}, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "keyed")}},
		"a choice that needs a key, without one":        {columns: plain, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "keyed")}, wantErr: "Stored as Keyed needs a primary key"},
		"columns shown for the choice set":              {columns: plain, key: []string{"id"}, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "keyed"), picked("hash_by", "id", "label")}},
		"columns hidden by the choice set":              {columns: plain, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "columnar"), picked("hash_by", "id")}, wantErr: "Hash partitions applies only where Stored as is Keyed"},
		"columns hidden by the default choice":          {columns: plain, options: []*dbselectv1.CreateOptionValue{picked("hash_by", "id")}, wantErr: "applies only where"},
		"text":                                          {columns: plain, options: []*dbselectv1.CreateOptionValue{texted("order_by", "(id, label)")}},
		"an option this engine does not declare":        {columns: plain, options: []*dbselectv1.CreateOptionValue{texted("engine", "Log")}, wantErr: `take no option "engine"`},
		"an option on an engine that declares none":     {declared: []*dbselectv1.CreateOption{}, columns: plain, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "keyed")}, wantErr: `take no option "stored_as"`},
		"an option given twice":                         {columns: plain, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "columnar"), chose("stored_as", "columnar")}, wantErr: "Stored as is given twice"},
		"text for a choice":                             {columns: plain, options: []*dbselectv1.CreateOptionValue{texted("stored_as", "keyed")}, wantErr: "Stored as takes one of its choices"},
		"columns for text":                              {columns: plain, options: []*dbselectv1.CreateOptionValue{picked("order_by", "id")}, wantErr: "Order by takes text"},
		"a choice for columns":                          {columns: plain, key: []string{"id"}, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "keyed"), chose("hash_by", "id")}, wantErr: "Hash partitions takes columns of the table"},
		"a value of no kind":                            {columns: plain, options: []*dbselectv1.CreateOptionValue{dbselectv1.CreateOptionValue_builder{OptionId: proto.String("order_by")}.Build()}, wantErr: "Order by takes text"},
		"a choice not in the list":                      {columns: plain, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "orc")}, wantErr: `"orc" is not a choice of Stored as`},
		"a column the table lacks":                      {columns: plain, key: []string{"id"}, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "keyed"), picked("hash_by", "ts")}, wantErr: "Hash partitions names ts, which is not a column of the table"},
		"a column named twice":                          {columns: plain, key: []string{"id"}, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "keyed"), picked("hash_by", "id", "id")}, wantErr: "Hash partitions names id twice"},
		"more columns than the option takes":            {columns: append(plain, column("ts", "TIMESTAMP", true, "")), key: []string{"id"}, options: []*dbselectv1.CreateOptionValue{chose("stored_as", "keyed"), picked("hash_by", "id", "label", "ts")}, wantErr: "Hash partitions takes at most 2 columns"},
		"a hidden choice option's rules do not hold":    {declared: []*dbselectv1.CreateOption{choiceOption("kind", "Kind", choice("a", "A", false, false), choice("b", "B", false, false)), shownWhen(choiceOption("format", "Format", choice("strict", "Strict", true, true)), "kind", "b")}, columns: defaulted},
		"a shown choice option's rules hold":            {declared: []*dbselectv1.CreateOption{choiceOption("kind", "Kind", choice("a", "A", false, false), choice("b", "B", false, false)), shownWhen(choiceOption("format", "Format", choice("strict", "Strict", true, false)), "kind", "b")}, columns: plain, options: []*dbselectv1.CreateOptionValue{chose("kind", "b")}, wantErr: "Format Strict needs a primary key"},
		"an option hidden by one that is itself hidden": {declared: []*dbselectv1.CreateOption{choiceOption("kind", "Kind", choice("a", "A", false, false), choice("b", "B", false, false)), shownWhen(choiceOption("format", "Format", choice("strict", "Strict", false, false)), "kind", "b"), shownWhen(dbselectv1.CreateOption_builder{Id: proto.String("note"), Label: proto.String("Note"), Text: &dbselectv1.TextOption{}}.Build(), "format", "strict")}, columns: plain, options: []*dbselectv1.CreateOptionValue{texted("note", "x")}, wantErr: "Note applies only where Format is Strict"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			declared := tt.declared
			if declared == nil {
				declared = declaredOptions()
			}
			table := dbselectv1.TableSpec_builder{Columns: tt.columns, PrimaryKey: tt.key, Options: tt.options}.Build()
			err := CheckOptions(declared, table)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("got %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestOptionValue(t *testing.T) {
	table := dbselectv1.TableSpec_builder{Options: []*dbselectv1.CreateOptionValue{chose("stored_as", "keyed"), picked("hash_by", "id")}}.Build()
	tests := map[string]struct {
		table *dbselectv1.TableSpec
		id    string
		want  *dbselectv1.CreateOptionValue
	}{
		"a choice set":            {table: table, id: "stored_as", want: chose("stored_as", "keyed")},
		"a choice left out":       {table: &dbselectv1.TableSpec{}, id: "stored_as", want: chose("stored_as", "plain")},
		"columns set":             {table: table, id: "hash_by", want: picked("hash_by", "id")},
		"columns left out":        {table: &dbselectv1.TableSpec{}, id: "hash_by", want: picked("hash_by")},
		"text left out":           {table: table, id: "order_by", want: texted("order_by", "")},
		"an option not declared":  {table: table, id: "engine"},
		"an option set, declared": {table: dbselectv1.TableSpec_builder{Options: []*dbselectv1.CreateOptionValue{texted("order_by", "id")}}.Build(), id: "order_by", want: texted("order_by", "id")},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := OptionValue(declaredOptions(), tt.table, tt.id); !proto.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCheckCreateOptions(t *testing.T) {
	creates := declaring(dbselectv1.Capability_CAPABILITY_CREATE_TABLE)
	text := func(id, label string) *dbselectv1.CreateOption {
		return dbselectv1.CreateOption_builder{Id: proto.String(id), Label: proto.String(label), Text: &dbselectv1.TextOption{}}.Build()
	}
	tests := map[string]struct {
		support []Support
		options []*dbselectv1.CreateOption
		wantErr string
	}{
		"none":                     {support: declaring()},
		"options the dialog draws": {support: creates, options: declaredOptions()},
		"options on an engine that creates no table": {support: declaring(), options: declaredOptions(), wantErr: "CAPABILITY_CREATE_TABLE is not"},
		"an option with no id":                       {support: creates, options: []*dbselectv1.CreateOption{text("", "Note")}, wantErr: "has no id"},
		"an option declared twice":                   {support: creates, options: []*dbselectv1.CreateOption{text("note", "Note"), text("note", "Note")}, wantErr: `"note" is declared twice`},
		"an option with no label":                    {support: creates, options: []*dbselectv1.CreateOption{text("note", "")}, wantErr: "has no label"},
		"an option of no kind":                       {support: creates, options: []*dbselectv1.CreateOption{dbselectv1.CreateOption_builder{Id: proto.String("note"), Label: proto.String("Note")}.Build()}, wantErr: "has no kind"},
		"a choice option with no choices":            {support: creates, options: []*dbselectv1.CreateOption{choiceOption("kind", "Kind")}, wantErr: "has no choices"},
		"a choice with no id":                        {support: creates, options: []*dbselectv1.CreateOption{choiceOption("kind", "Kind", choice("", "A", false, false))}, wantErr: "a choice with no id"},
		"a choice twice":                             {support: creates, options: []*dbselectv1.CreateOption{choiceOption("kind", "Kind", choice("a", "A", false, false), choice("a", "A", false, false))}, wantErr: `the choice "a" twice`},
		"a choice with no label":                     {support: creates, options: []*dbselectv1.CreateOption{choiceOption("kind", "Kind", choice("a", "", false, false))}, wantErr: `the choice "a" with no label`},
		"a condition on a later option":              {support: creates, options: []*dbselectv1.CreateOption{shownWhen(text("note", "Note"), "kind", "a"), choiceOption("kind", "Kind", choice("a", "A", false, false))}, wantErr: "not a choice option declared before it"},
		"a condition on text":                        {support: creates, options: []*dbselectv1.CreateOption{text("kind", "Kind"), shownWhen(text("note", "Note"), "kind", "a")}, wantErr: "not a choice option declared before it"},
		"a condition on no choice":                   {support: creates, options: []*dbselectv1.CreateOption{choiceOption("kind", "Kind", choice("a", "A", false, false)), shownWhen(text("note", "Note"), "kind")}, wantErr: "shown for no choice"},
		"a condition on a choice it lacks":           {support: creates, options: []*dbselectv1.CreateOption{choiceOption("kind", "Kind", choice("a", "A", false, false)), shownWhen(text("note", "Note"), "kind", "b")}, wantErr: `"b", which is not one of its choices`},
		"a condition on itself":                      {support: creates, options: []*dbselectv1.CreateOption{shownWhen(choiceOption("kind", "Kind", choice("a", "A", false, false)), "kind", "a")}, wantErr: "not a choice option declared before it"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := checkCreateOptions(Traits{Support: tt.support, CreateOptions: tt.options})
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("got %v, want %q", err, tt.wantErr)
			}
		})
	}
}
