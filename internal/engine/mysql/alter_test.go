package mysql

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const declared = "CREATE TABLE `people` (\n" +
	"  `id` int NOT NULL AUTO_INCREMENT,\n" +
	"  `na``me` varchar(100) CHARACTER SET latin1 COLLATE latin1_bin NOT NULL DEFAULT 'it''s, (new)' COMMENT 'full, name',\n" +
	"  `mood` enum('glad','it''s fine') DEFAULT NULL,\n" +
	"  `score` decimal(5,2) unsigned DEFAULT '1.50',\n" +
	"  `seen` timestamp NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,\n" +
	"  `extra` longtext CHARACTER SET utf8mb4 COLLATE utf8mb4_bin DEFAULT NULL CHECK (json_valid(`extra`)),\n" +
	"  `hidden` int DEFAULT (1 + 2) /*!80023 INVISIBLE */,\n" +
	"  `packed` varchar(100) /*M!100301 COMPRESSED*/ CHARACTER SET latin1 COLLATE latin1_swedish_ci DEFAULT 'q',\n" +
	"  `total` int GENERATED ALWAYS AS ((`id` + 1)) STORED COMMENT 'gen',\n" +
	"  PRIMARY KEY (`id`),\n" +
	"  UNIQUE KEY `people_name` (`na``me`)\n" +
	") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4"

func TestColumnDefinition(t *testing.T) {
	tests := map[string]struct {
		column string
		want   string
		absent bool
	}{
		"a column":                         {column: "id", want: "int NOT NULL AUTO_INCREMENT"},
		"a name that holds a backtick":     {column: "na`me", want: "varchar(100) CHARACTER SET latin1 COLLATE latin1_bin NOT NULL DEFAULT 'it''s, (new)' COMMENT 'full, name'"},
		"the last column":                  {column: "hidden", want: "int DEFAULT (1 + 2) /*!80023 INVISIBLE */"},
		"a key of the column's name":       {column: "people_name", absent: true},
		"a column the table does not have": {column: "nope", absent: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := columnDefinition(declared, tt.column)
			if ok == tt.absent || got != tt.want {
				t.Errorf("got %q, %t", got, ok)
			}
		})
	}
}

func TestAttributes(t *testing.T) {
	got := attributes("varchar(100) NOT NULL DEFAULT 'it''s, (new) \\' x' COMMENT 'a (b' /*!80023 INVISIBLE */")
	want := []string{"varchar(100)", "NOT", "NULL", "DEFAULT", "'it''s, (new) \\' x'", "COMMENT", "'a (b'", "/*!80023 INVISIBLE */"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestRedefine(t *testing.T) {
	change := func(dataType string, nullable *bool) *dbselectv1.AlterColumn {
		c := dbselectv1.AlterColumn_builder{Nullable: nullable}.Build()
		if dataType != "" {
			c.SetDataType(dataType)
		}
		return c
	}
	tests := map[string]struct {
		column string
		change *dbselectv1.AlterColumn
		want   string
	}{
		"a type keeps the auto-increment": {
			column: "id", change: change("bigint", nil),
			want: "bigint NOT NULL AUTO_INCREMENT",
		},
		"a type of text keeps the character set, the default, and the comment": {
			column: "na`me", change: change(" text ", nil),
			want: "text CHARACTER SET latin1 COLLATE latin1_bin NOT NULL DEFAULT 'it''s, (new)' COMMENT 'full, name'",
		},
		"a type of text that names a collation has its own": {
			column: "na`me", change: change("varchar(120) COLLATE utf8mb4_bin", nil),
			want: "varchar(120) COLLATE utf8mb4_bin NOT NULL DEFAULT 'it''s, (new)' COMMENT 'full, name'",
		},
		"a type of a character set of its own drops the old one": {
			column: "na`me", change: change("nvarchar(120)", nil),
			want: "nvarchar(120) NOT NULL DEFAULT 'it''s, (new)' COMMENT 'full, name'",
		},
		"a type that is not text drops the character set": {
			column: "na`me", change: change("varbinary(100)", nil),
			want: "varbinary(100) NOT NULL DEFAULT 'it''s, (new)' COMMENT 'full, name'",
		},
		"an ENUM of labels that name a character set keeps it": {
			column: "na`me", change: change("enum('binary', 'collate')", nil),
			want: "enum('binary', 'collate') CHARACTER SET latin1 COLLATE latin1_bin NOT NULL DEFAULT 'it''s, (new)' COMMENT 'full, name'",
		},
		"a compressed column stays one": {
			column: "packed", change: change("varchar(200)", proto.Bool(false)),
			want: "varchar(200) /*M!100301 COMPRESSED*/ CHARACTER SET latin1 COLLATE latin1_swedish_ci NOT NULL DEFAULT 'q'",
		},
		"a generated column says whether it takes NULL after its expression": {
			column: "total", change: change("bigint", proto.Bool(false)),
			want: "bigint GENERATED ALWAYS AS ((`id` + 1)) STORED NOT NULL COMMENT 'gen'",
		},
		"a type replaces its unsigned": {
			column: "score", change: change("decimal(8,3)", nil),
			want: "decimal(8,3) DEFAULT '1.50'",
		},
		"a timestamp says that it takes NULL": {
			column: "score", change: change("timestamp(3)", nil),
			want: "timestamp(3) NULL DEFAULT '1.50'",
		},
		"not null takes the place of a default of NULL": {
			column: "mood", change: change("", proto.Bool(false)),
			want: "enum('glad','it''s fine') NOT NULL",
		},
		"not null goes after the character set and keeps a check": {
			column: "extra", change: change("", proto.Bool(false)),
			want: "longtext CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (json_valid(`extra`))",
		},
		"not null replaces a written NULL and keeps a default that is not NULL": {
			column: "seen", change: change("", proto.Bool(false)),
			want: "timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP",
		},
		"nullable is written out": {
			column: "na`me", change: change("", proto.Bool(true)),
			want: "varchar(100) CHARACTER SET latin1 COLLATE latin1_bin NULL DEFAULT 'it''s, (new)' COMMENT 'full, name'",
		},
		"nullable keeps a default of NULL": {
			column: "mood", change: change("", proto.Bool(true)),
			want: "enum('glad','it''s fine') NULL DEFAULT NULL",
		},
		"a type and not null together": {
			column: "hidden", change: change("bigint unsigned", proto.Bool(false)),
			want: "bigint unsigned NOT NULL DEFAULT (1 + 2) /*!80023 INVISIBLE */",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			current, ok := columnDefinition(declared, tt.column)
			if !ok {
				t.Fatal("the column is not in the fixture")
			}
			if got := redefine(current, tt.change); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}
