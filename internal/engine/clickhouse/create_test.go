package clickhouse

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func TestPlanCreate(t *testing.T) {
	columns := []*dbselectv1.ColumnSpec{
		dbselectv1.ColumnSpec_builder{Name: proto.String("id"), DataType: proto.String("UInt64")}.Build(),
		dbselectv1.ColumnSpec_builder{Name: proto.String("day"), DataType: proto.String("Date"), Nullable: proto.Bool(true)}.Build(),
	}
	const made = "CREATE TABLE `s`.`t` (\n  `id` UInt64 NOT NULL,\n  `day` Date NULL\n)\nENGINE = "
	tests := map[string]struct {
		key     []string
		engine  string
		order   string
		part    string
		want    string
		wantErr string
	}{
		"a MergeTree by its key":                     {key: []string{"id"}, want: made + "MergeTree\nORDER BY `id`"},
		"a MergeTree by a key of two":                {key: []string{"id", "day"}, want: made + "MergeTree\nORDER BY (`id`, `day`)"},
		"a MergeTree by nothing":                     {want: made + "MergeTree\nORDER BY tuple()"},
		"an Order by typed":                          {order: "(day, id)", want: made + "MergeTree\nORDER BY (day, id)"},
		"an Order by beside a key":                   {key: []string{"day"}, order: "(day, id)", want: made + "MergeTree\nPRIMARY KEY `day`\nORDER BY (day, id)"},
		"partitioned":                                {key: []string{"id"}, part: "toYYYYMM(day)", want: made + "MergeTree\nPARTITION BY toYYYYMM(day)\nORDER BY `id`"},
		"an engine typed with parameters":            {key: []string{"id"}, engine: "ReplacingMergeTree(day)", want: made + "ReplacingMergeTree(day)\nORDER BY `id`"},
		"a Replicated engine":                        {key: []string{"id"}, engine: "ReplicatedMergeTree('/t/{shard}', '{replica}')", want: made + "ReplicatedMergeTree('/t/{shard}', '{replica}')\nORDER BY `id`"},
		"white space around the text":                {engine: "  SummingMergeTree ", order: " id ", part: " day ", want: made + "SummingMergeTree\nPARTITION BY day\nORDER BY id"},
		"a Log table":                                {engine: "Log", want: made + "Log"},
		"a Memory table":                             {engine: "Memory", want: made + "Memory"},
		"a Log table with a key":                     {engine: "Log", key: []string{"id"}, wantErr: "the Log engine takes no primary key"},
		"a Memory table sorted":                      {engine: "Memory", order: "id", wantErr: "the Memory engine takes no Order by,"},
		"a Log table sorted, partitioned, and keyed": {engine: "Log", key: []string{"id"}, order: "id", part: "day", wantErr: "the Log engine takes no Order by or Partition by or primary key"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var options []*dbselectv1.CreateOptionValue
			for id, text := range map[string]string{engineOption: tc.engine, orderByOption: tc.order, partitionByOption: tc.part} {
				if text != "" {
					options = append(options, dbselectv1.CreateOptionValue_builder{OptionId: proto.String(id), Text: proto.String(text)}.Build())
				}
			}
			spec := dbselectv1.TableSpec_builder{Columns: columns, PrimaryKey: tc.key, Options: options}.Build()
			if err := engine.CheckOptions(createOptions, spec); err != nil {
				t.Fatalf("CheckOptions: %v", err)
			}
			stmts, err := (&DB{}).PlanCreate("s", "t", spec)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(stmts) != 1 || stmts[0].SQL != tc.want {
				t.Errorf("got\n%s\nwant\n%s", engine.Displays(stmts), tc.want)
			}
		})
	}
}
