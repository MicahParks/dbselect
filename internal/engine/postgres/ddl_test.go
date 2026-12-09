package postgres

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func column(name, dataType string, nullable bool, opts ...func(*dbselectv1.ColumnDetails)) *dbselectv1.ColumnDetails {
	c := &dbselectv1.ColumnDetails{}
	c.SetName(name)
	c.SetDataType(dataType)
	c.SetNullable(nullable)
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func TestDefinition(t *testing.T) {
	table := &dbselectv1.RelationDetails{}
	table.SetSchema("public")
	table.SetName("order item")
	table.SetKind(dbselectv1.RelationKind_RELATION_KIND_TABLE)
	table.SetComment("it's a table")
	table.SetColumns([]*dbselectv1.ColumnDetails{
		column("id", "integer", false, func(c *dbselectv1.ColumnDetails) { c.SetIdentity("always") }),
		column("name", "text", false, func(c *dbselectv1.ColumnDetails) { c.SetDefaultValue("'x'::text"); c.SetComment("the name") }),
		column("total", "numeric", true, func(c *dbselectv1.ColumnDetails) { c.SetGenerated("price * qty") }),
	})
	pk := &dbselectv1.Constraint{}
	pk.SetName("order_item_pkey")
	pk.SetDefinition("PRIMARY KEY (id)")
	table.SetConstraints([]*dbselectv1.Constraint{pk})
	pkIndex := &dbselectv1.Index{}
	pkIndex.SetName("order_item_pkey")
	pkIndex.SetDefinition("CREATE UNIQUE INDEX order_item_pkey ON public.\"order item\" USING btree (id)")
	nameIndex := &dbselectv1.Index{}
	nameIndex.SetName("order_item_name_idx")
	nameIndex.SetDefinition("CREATE INDEX order_item_name_idx ON public.\"order item\" USING btree (name)")
	table.SetIndexes([]*dbselectv1.Index{pkIndex, nameIndex})

	view := &dbselectv1.RelationDetails{}
	view.SetSchema("public")
	view.SetName("v")
	view.SetKind(dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW)

	foreign := &dbselectv1.RelationDetails{}
	foreign.SetSchema("ext")
	foreign.SetName("remote")
	foreign.SetKind(dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE)
	foreign.SetColumns([]*dbselectv1.ColumnDetails{column("id", "bigint", true)})

	plain := &dbselectv1.RelationDetails{}
	plain.SetSchema("public")
	plain.SetName("facts")
	plain.SetKind(dbselectv1.RelationKind_RELATION_KIND_TABLE)
	plain.SetColumns([]*dbselectv1.ColumnDetails{column("id", "integer", true)})

	cases := map[string]struct {
		rel     *dbselectv1.RelationDetails
		body    string
		clauses tableClauses
		want    string
	}{
		"table with identity, default, generated column, constraint, index, and comments": {
			rel: table,
			want: `CREATE TABLE "public"."order item" (
    "id" integer NOT NULL GENERATED ALWAYS AS IDENTITY,
    "name" text NOT NULL DEFAULT 'x'::text,
    "total" numeric GENERATED ALWAYS AS (price * qty) STORED,
    CONSTRAINT "order_item_pkey" PRIMARY KEY (id)
);

CREATE INDEX order_item_name_idx ON public."order item" USING btree (name);

COMMENT ON TABLE "public"."order item" IS 'it''s a table';
COMMENT ON COLUMN "public"."order item"."name" IS 'the name';
`,
		},
		"partitioned table": {
			rel:     table,
			clauses: tableClauses{partitionKey: "RANGE (id)"},
			want: `CREATE TABLE "public"."order item" (
    "id" integer NOT NULL GENERATED ALWAYS AS IDENTITY,
    "name" text NOT NULL DEFAULT 'x'::text,
    "total" numeric GENERATED ALWAYS AS (price * qty) STORED,
    CONSTRAINT "order_item_pkey" PRIMARY KEY (id)
) PARTITION BY RANGE (id);

CREATE INDEX order_item_name_idx ON public."order item" USING btree (name);

COMMENT ON TABLE "public"."order item" IS 'it''s a table';
COMMENT ON COLUMN "public"."order item"."name" IS 'the name';
`,
		},
		"materialized view": {
			rel:  view,
			body: " SELECT 1;",
			want: "CREATE MATERIALIZED VIEW \"public\".\"v\" AS\n SELECT 1;\n",
		},
		"a table on another access method, with storage parameters": {
			rel:     plain,
			clauses: tableClauses{accessMethod: "columnar", options: "fillfactor=70"},
			want:    "CREATE TABLE \"public\".\"facts\" (\n    \"id\" integer\n) USING columnar WITH (fillfactor=70);\n",
		},
		"foreign table": {
			rel:  foreign,
			body: "srv",
			want: "CREATE FOREIGN TABLE \"ext\".\"remote\" (\n    \"id\" bigint\n) SERVER \"srv\";\n",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := definition(tc.rel, tc.body, tc.clauses); got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}
