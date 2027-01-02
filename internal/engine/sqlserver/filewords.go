package sqlserver

import "github.com/MicahParks/dbselect/internal/engine"

// FileWords is SQL Server's.
func (*DB) FileWords() engine.FileWords {
	return engine.FileWords{Engine: "SQL Server", Types: fileTypes, Literal: keptLiteral, Bits: true, Identity: "identity", Folds: true}
}

var fileTypes = func() map[string]engine.FileType {
	out := map[string]engine.FileType{
		"int": {Name: "int"}, "integer": {Name: "int"}, "double precision": {Name: "float"}, "rowversion": {Name: "timestamp"},
		"decimal": {Name: "decimal%", Max: 2, Assumed: "18,0", Scaled: true}, "dec": {Name: "decimal%", Max: 2, Assumed: "18,0", Scaled: true},
		"numeric": {Name: "numeric%", Max: 2, Assumed: "18,0", Scaled: true},
		"time":    {Name: "time%", Max: 1, Assumed: "7"}, "datetime2": {Name: "datetime2%", Max: 1, Assumed: "7"}, "datetimeoffset": {Name: "datetimeoffset%", Max: 1, Assumed: "7"},
	}
	// SQL Server takes one of these without a length as of one character, which no file means.
	for _, name := range []string{"char", "varchar", "nchar", "nvarchar", "binary", "varbinary", "vector"} {
		out[name] = engine.FileType{Name: name + "%", Min: 1, Max: 1}
	}
	for _, name := range []string{
		"bigint", "smallint", "tinyint", "bit", "money", "smallmoney", "float", "real", "text", "ntext", "image", "date", "datetime", "smalldatetime", "uniqueidentifier",
		"xml", "json", "sql_variant", "hierarchyid", "geography", "geometry", "timestamp", "sysname",
	} {
		out[name] = engine.FileType{Name: name}
	}
	return out
}()
