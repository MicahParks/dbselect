package oracle

import (
	"regexp"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

var lowerName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// FileWords is Oracle's, which makes a plain name upper case.
func (*DB) FileWords() engine.FileWords {
	return engine.FileWords{
		Engine: "Oracle", Types: fileTypes, Bits: true, Identity: "identity", NoUpdate: true, Folds: true,
		Fold: func(name string) string {
			if lowerName.MatchString(name) {
				return strings.ToUpper(name)
			}
			return name
		},
	}
}

var fileTypes = func() map[string]engine.FileType {
	out := map[string]engine.FileType{
		"number":           {Name: "NUMBER%", Max: 2, Scaled: true},
		"varchar2":         {Name: "VARCHAR2%", Min: 1, Max: 1},
		"varchar":          {Name: "VARCHAR2%", Min: 1, Max: 1},
		"nvarchar2":        {Name: "NVARCHAR2%", Min: 1, Max: 1},
		"char":             {Name: "CHAR%", Max: 1, Assumed: "1"},
		"nchar":            {Name: "NCHAR%", Max: 1, Assumed: "1"},
		"raw":              {Name: "RAW%", Min: 1, Max: 1},
		"float":            {Name: "FLOAT%", Max: 1, Assumed: "126"},
		"double precision": {Name: "FLOAT(126)"},
		"real":             {Name: "FLOAT(63)"},

		"timestamp":                      {Name: "TIMESTAMP%", Max: 1, Assumed: "6"},
		"timestamp with time zone":       {Name: "TIMESTAMP% WITH TIME ZONE", Max: 1, Assumed: "6"},
		"timestamp with local time zone": {Name: "TIMESTAMP% WITH LOCAL TIME ZONE", Max: 1, Assumed: "6"},
		"interval year to month":         {Name: "INTERVAL YEAR% TO MONTH", Max: 1, Assumed: "2"},
		"interval day to second":         {Name: "INTERVAL DAY% TO SECOND%", Max: 1, Assumed: "2|6"},
	}
	for _, name := range []string{"integer", "int", "smallint"} {
		out[name] = engine.FileType{Name: "NUMBER(*,0)"}
	}
	for _, name := range []string{"decimal", "numeric", "dec"} {
		out[name] = engine.FileType{Name: "NUMBER%", Max: 2, Assumed: "*,0", Scaled: true}
	}
	for _, name := range []string{"binary_float", "binary_double", "clob", "nclob", "blob", "long", "long raw", "date", "rowid", "json", "boolean", "xmltype"} {
		out[name] = engine.FileType{Name: strings.ToUpper(name)}
	}
	return out
}()
