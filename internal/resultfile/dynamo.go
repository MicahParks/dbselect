package resultfile

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

var (
	dynamoNumber = regexp.MustCompile(`^[-+]?(\d+\.?\d*|\.\d+)([eE][-+]?\d+)?$`)
	jsonString   = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

// dynamoLiteral writes a value as PartiQL does, as the first of its attribute's types that reads its text, since DynamoDB
// keeps a number apart from its text.
func dynamoLiteral(dataType string) literal {
	kinds := strings.Split(dataType, " | ")
	return func(o *out, cell *dbselectv1.Cell) {
		text, class := cell.GetText(), cell.GetClass()
		if class != dbselectv1.CellClass_CELL_CLASS_TEXT {
			for _, kind := range kinds {
				if sql, ok := dynamoKind(kind, text); ok {
					o.str(sql)
					if sql == "NULL" {
						inexact(o, "PartiQL has no literal of bytes")
					} else if class == dbselectv1.CellClass_CELL_CLASS_ENCODED {
						inexact(o, "a set or bytes in a document are shown as a list or text")
					}
					return
				}
			}
		}
		o.str(partiqlText(text))
	}
}

func dynamoKind(kind, text string) (string, bool) {
	opens := func(with string) bool { return strings.HasPrefix(text, with) && json.Valid([]byte(text)) }
	switch kind {
	case "N":
		return text, dynamoNumber.MatchString(text)
	case "BOOL":
		return text, text == "true" || text == "false"
	case "B":
		_, err := base64.StdEncoding.DecodeString(text)
		return "NULL", err == nil
	case "BS":
		return "NULL", opens("[")
	case "M":
		return partiql(text), opens("{")
	case "L":
		return partiql(text), opens("[")
	case "SS", "NS":
		if !opens("[") || (kind == "SS") != strings.HasPrefix(text, `["`) {
			return "", false
		}
		return "<<" + partiql(text[1:len(text)-1]) + ">>", true
	}
	return "", false
}

// partiql is JSON as PartiQL writes it, which quotes a text otherwise.
func partiql(text string) string {
	return jsonString.ReplaceAllStringFunc(text, func(quoted string) string {
		var s string
		_ = json.Unmarshal([]byte(quoted), &s)
		return partiqlText(s)
	})
}

func partiqlText(text string) string {
	return "'" + strings.ReplaceAll(text, "'", "''") + "'"
}

// item writes a row as the item it is, without the attributes that it lacks.
func (s *inserts) item(o *out, cells []*dbselectv1.Cell) {
	o.str("INSERT INTO " + s.table + " VALUE {")
	lead := ""
	for i, column := range s.columns {
		_, null, absent := value(cells, i)
		if absent {
			continue
		}
		o.str(lead + partiqlText(column.GetName()) + ": ")
		lead = ", "
		if null {
			o.str("NULL")
		} else {
			s.literals[i](o, cells[i])
			noted(o, cells[i])
		}
	}
	o.str("};\n")
}
