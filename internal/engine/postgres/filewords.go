package postgres

import (
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.EnumCreator = (*PostgreSQL)(nil)

// PlanCreateEnum makes an enum type.
func (*PostgreSQL) PlanCreateEnum(schema, name string, labels []string) []engine.Statement {
	quoted := make([]string, len(labels))
	for i, label := range labels {
		quoted[i] = engine.Literal(label)
	}
	return []engine.Statement{engine.DDL("CREATE TYPE " + ident(schema, name) + " AS ENUM (" + strings.Join(quoted, ", ") + ")")}
}

func (*PostgreSQL) PlanDropEnum(schema, name string) []engine.Statement {
	return []engine.Statement{engine.DDL("DROP TYPE " + ident(schema, name))}
}

// FileWords is PostgreSQL's, which CockroachDB shares.
func (d *DB) FileWords() engine.FileWords {
	return engine.FileWords{
		Engine: "PostgreSQL", Types: fileTypes, Short: shortType, Arrays: true, Enums: true, Identity: "by default", Restricts: true,
	}
}

var fileTypes = func() map[string]engine.FileType {
	out := map[string]engine.FileType{
		"numeric": {Name: "numeric%", Max: 2, Scaled: true},
		"decimal": {Name: "numeric%", Max: 2, Scaled: true},
		"varchar": {Name: "character varying%", Max: 1},
		"char":    {Name: "character%", Max: 1, Assumed: "1"},
		"bit":     {Name: "bit%", Max: 1, Assumed: "1"},
		"varbit":  {Name: "bit varying%", Max: 1},

		"time":        {Name: "time% without time zone", Max: 1},
		"timetz":      {Name: "time% with time zone", Max: 1},
		"timestamp":   {Name: "timestamp% without time zone", Max: 1},
		"timestamptz": {Name: "timestamp% with time zone", Max: 1},
		"interval":    {Name: "interval%", Max: 1},

		"smallserial": {Name: "smallint", Serial: true},
		"serial":      {Name: "integer", Serial: true},
		"bigserial":   {Name: "bigint", Serial: true},
	}
	for name, same := range map[string][]string{
		"varchar":     {"character varying"},
		"char":        {"character", "bpchar"},
		"varbit":      {"bit varying"},
		"time":        {"time without time zone"},
		"timetz":      {"time with time zone"},
		"timestamp":   {"timestamp without time zone"},
		"timestamptz": {"timestamp with time zone"},
		"smallserial": {"serial2"},
		"serial":      {"serial4"},
		"bigserial":   {"serial8"},
	} {
		for _, s := range same {
			out[s] = out[name]
		}
	}
	for name, same := range map[string][]string{
		"smallint": {"int2"}, "integer": {"int", "int4"}, "bigint": {"int8"}, "real": {"float4"}, "double precision": {"float8", "float"}, "boolean": {"bool"},
	} {
		for _, s := range append(same, name) {
			out[s] = engine.FileType{Name: name}
		}
	}
	for _, name := range []string{
		"money", "text", "bytea", "date", "uuid", "json", "jsonb", "jsonpath", "xml", "inet", "cidr", "macaddr", "macaddr8", "tsvector", "tsquery", "point", "line", "lseg",
		"box", "path", "polygon", "circle", "int4range", "int8range", "numrange", "tsrange", "tstzrange", "daterange", "int4multirange", "int8multirange", "nummultirange",
		"tsmultirange", "tstzmultirange", "datemultirange", "oid", "name", "regclass", "regtype", "pg_lsn",
	} {
		out[name] = engine.FileType{Name: name}
	}
	return out
}()

// shortNames are the long names of format_type and the ones a person writes, what is in parentheses kept.
var shortNames = [][2]string{
	{"character varying", "varchar"}, {"character", "char"}, {"bit varying", "varbit"}, {"double precision", "float8"}, {"timestamp with time zone", "timestamptz"},
	{"timestamp without time zone", "timestamp"}, {"time with time zone", "timetz"}, {"time without time zone", "time"},
}

func shortType(dataType string) string {
	words, argument := dataType, ""
	if open, end := strings.IndexByte(dataType, '('), strings.IndexByte(dataType, ')'); open > 0 && end > open {
		words, argument = dataType[:open]+dataType[end+1:], dataType[open:end+1]
	}
	if i := slices.IndexFunc(shortNames, func(n [2]string) bool { return n[0] == words }); i >= 0 {
		return shortNames[i][1] + argument
	}
	return dataType
}
