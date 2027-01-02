package mysql

import (
	"context"
	"database/sql"
	"regexp"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// laterTime is a TIMESTAMP that reads as one before it does.
const laterTime = "its time comes twice as the clocks go back, and the first is stored"

var (
	// typedJSON is a document that may hold a value of a type that its text does not tell: a day, a time of six digits
	// after the second, bytes, or a DECIMAL.
	typedJSON = regexp.MustCompile(`"(\d{4}-\d\d-\d\d( \d\d:\d\d:\d\d\.\d{6})?|-?\d{2,3}:\d\d:\d\d\.\d{6}|base64:type\d+:[^"]*)"|\d\.\d|\d{18}`)
	// surelyBytes and surelyDecimal are what the server writes of no other value.
	surelyBytes   = regexp.MustCompile(`"base64:type\d+:`)
	surelyDecimal = regexp.MustCompile(`[:\[, ]-?\d+\.\d+0[,\]} ]|^-?\d+\.\d+0$`)
	quotedJSON    = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

// inexact is why a value of a query's result is stored as another where its text is written back, as far as the text
// alone tells. A page's is asked of the server.
func inexact(v any, c *sql.ColumnType) string {
	if c.DatabaseTypeName() != "JSON" {
		return ""
	}
	text, ok := v.([]byte)
	if !ok {
		return ""
	}
	return surely(text)
}

func surely(document []byte) string {
	return typesLost(false, false, surelyBytes.Match(document), surelyDecimal.Match(quotedJSON.ReplaceAll(document, []byte(`""`))))
}

func typesLost(dates, times, bytes, decimals bool) string {
	texts, doubles := engine.Lost{Become: "text"}, engine.Lost{Become: "DOUBLEs"}
	if dates {
		texts.Values = append(texts.Values, "dates")
	}
	if times {
		texts.Values = append(texts.Values, "times")
	}
	if bytes {
		texts.Values = append(texts.Values, "bytes")
	}
	if decimals {
		doubles.Values = []string{"DECIMALs"}
	}
	return engine.JSONLoses(texts, doubles)
}

// doubts are the cells of a table's page whose text may be stored as another value.
func (d *DB) doubts(ctx context.Context, result *dbselectv1.ResultSet) ([]sqldb.Doubt, error) {
	if d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		// Its JSON is text.
		return d.timeDoubts(ctx, result)
	}
	out, err := d.timeDoubts(ctx, result)
	for n, c := range result.GetColumns() {
		if c.GetDataType() != "json" || !anyCell(result, n, typedJSON.MatchString) {
			continue
		}
		out = append(out, sqldb.Doubt{
			Column: n,
			// Each value within, and the document itself.
			Ask: "(SELECT GROUP_CONCAT(DISTINCT JSON_TYPE(held.v)) FROM JSON_TABLE(JSON_EXTRACT(" + quote(c.GetName()) + ", '$', '$**.*', '$**[*]'), '$[*]' COLUMNS (v JSON PATH '$')) held)",
			Tell: func(cell *dbselectv1.Cell, answer string) {
				types := map[string]bool{}
				for name := range strings.SplitSeq(answer, ",") {
					types[name] = true
				}
				cell.SetInexact(typesLost(types["DATE"] || types["DATETIME"], types["TIME"], types["BLOB"] || types["BIT"] || types["OPAQUE"], types["DECIMAL"]))
			},
		})
	}
	return out, err
}

// nightly is a time of the hours and the months that clocks are set back in.
var nightly = regexp.MustCompile(`^\d{4}-(0[1-5]|09|1[0-2])-\d\d (0[0-3]|23):`)

// timeDoubts are the TIMESTAMPs that may be the second of two that the session's zone shows alike.
func (d *DB) timeDoubts(ctx context.Context, result *dbselectv1.ResultSet) ([]sqldb.Doubt, error) {
	var out []sqldb.Doubt
	for n, c := range result.GetColumns() {
		if c.GetDataType() != "timestamp" || !anyCell(result, n, nightly.MatchString) {
			continue
		}
		name := quote(c.GetName())
		out = append(out, sqldb.Doubt{
			Column: n,
			Ask:    "UNIX_TIMESTAMP(" + name + ") > UNIX_TIMESTAMP(CAST(" + name + " AS DATETIME(6)))",
			Tell: func(cell *dbselectv1.Cell, answer string) {
				if answer == "1" {
					cell.SetInexact(laterTime)
				}
			},
		})
	}
	if len(out) == 0 {
		return nil, nil
	}
	// The clocks of most servers are UTC's, which are never set back.
	var zoned bool
	err := d.db.QueryRowContext(ctx, "SELECT IF(@@SESSION.time_zone = 'SYSTEM', @@system_time_zone, @@SESSION.time_zone) NOT IN ('UTC', 'GMT', '+00:00')").Scan(&zoned)
	if err != nil || !zoned {
		return nil, err
	}
	return out, nil
}

func anyCell(result *dbselectv1.ResultSet, n int, is func(text string) bool) bool {
	for _, row := range result.GetRows() {
		if cell := row.GetCells()[n]; !cell.GetIsNull() && is(cell.GetText()) {
			return true
		}
	}
	return false
}
