package mysql

import "github.com/MicahParks/dbselect/internal/engine"

// FileWords is MySQL's.
func (d *DB) FileWords() engine.FileWords {
	return engine.FileWords{
		Engine: "MySQL", Types: fileTypes, InlineEnum: true, Literal: literal, Backslash: true, Parens: true, Identity: "auto_increment",
		Now: []string{"now", "current_timestamp", "localtime", "localtimestamp"}, Folds: true,
	}
}

// FileWords is MariaDB's.
func (d *MariaDB) FileWords() engine.FileWords {
	words := d.DB.FileWords()
	words.Engine, words.Types, words.Alike = "MariaDB", mariaTypes, map[string]string{"json": "longtext"}
	return words
}

var (
	fileTypes  = types()
	mariaTypes = types("uuid", "inet4", "inet6")
)

func types(own ...string) map[string]engine.FileType {
	out := map[string]engine.FileType{
		"char": {Name: "char%", Max: 1, Assumed: "1"}, "varchar": {Name: "varchar%", Min: 1, Max: 1},
		"binary": {Name: "binary%", Max: 1, Assumed: "1"}, "varbinary": {Name: "varbinary%", Min: 1, Max: 1},
		"bit": {Name: "bit%", Max: 1, Assumed: "1"}, "time": {Name: "time%", Max: 1}, "datetime": {Name: "datetime%", Max: 1}, "timestamp": {Name: "timestamp%", Max: 1},
		"enum": {Name: "enum%", Min: 1, Labels: true}, "set": {Name: "set%", Min: 1, Labels: true},
		"bool": {Name: "tinyint(1)"}, "boolean": {Name: "tinyint(1)"},
	}
	for _, suffix := range []string{"", " unsigned"} {
		out["tinyint"+suffix] = engine.FileType{Name: "tinyint%" + suffix, Max: 1, Width: true, Told: "1"}
		for name, same := range map[string][]string{"smallint": nil, "mediumint": nil, "int": {"integer"}, "bigint": nil} {
			for _, s := range append(same, name) {
				// The display width of an integer says nothing of what it holds.
				out[s+suffix] = engine.FileType{Name: name + suffix, Max: 1, Width: true}
			}
		}
		for _, s := range []string{"decimal", "numeric", "dec", "fixed"} {
			out[s+suffix] = engine.FileType{Name: "decimal%" + suffix, Max: 2, Assumed: "10,0", Scaled: true}
		}
		out["float"+suffix] = engine.FileType{Name: "float%" + suffix, Max: 2}
		for _, s := range []string{"double", "double precision", "real"} {
			out[s+suffix] = engine.FileType{Name: "double%" + suffix, Max: 2}
		}
	}
	for _, name := range []string{
		"tinytext", "text", "mediumtext", "longtext", "tinyblob", "blob", "mediumblob", "longblob", "date", "json", "geometry", "point", "linestring", "polygon",
		"multipoint", "multilinestring", "multipolygon", "geometrycollection",
	} {
		out[name] = engine.FileType{Name: name}
	}
	out["year"] = engine.FileType{Name: "year", Max: 1, Width: true}
	for _, name := range own {
		out[name] = engine.FileType{Name: name}
	}
	out["vector"] = engine.FileType{Name: "vector%", Min: 1, Max: 1}
	return out
}
