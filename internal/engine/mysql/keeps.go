package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const keepsSQL = `
SELECT COLUMN_NAME, COLUMN_TYPE, LOWER(DATA_TYPE), NUMERIC_SCALE, DATETIME_PRECISION, CHARACTER_MAXIMUM_LENGTH
FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`

// keeps are what a table's columns lose of a value that the server takes in strict mode too, with a note at most.
func (d *DB) keeps(ctx context.Context, schema, name string) (map[string]sqldb.Column, error) {
	out := map[string]sqldb.Column{}
	err := d.each(ctx, keepsSQL, []any{schema, name}, func(rows *sql.Rows) error {
		var column, kind string
		var k keeper
		if err := rows.Scan(&column, &k.declared, &kind, &k.scale, &k.seconds, &k.length); err != nil {
			return err
		}
		c := sqldb.Column{Type: k.declared, Keep: k.of(kind)}
		if kind == "timestamp" && d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
			c.Read = readUTC
		}
		out[column] = c
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	return out, nil
}

// readUTC reads a moment written with the offset +00:00, as a Parquet file's is sent, into a TIMESTAMP: MySQL reads an
// offset and MariaDB refuses one. The server reads the moment's time in the session's zone as it stores it, so one that
// it would read as another moment, as in the hour a clock is set back, is left as it was, and refused.
func readUTC(param string) string {
	const (
		at    = "@dbselect_at"
		utc   = "LEFT(" + at + ", CHAR_LENGTH(" + at + ") - 6)"
		local = "CONVERT_TZ(" + utc + ", '+00:00', @@SESSION.time_zone)"
	)
	// The parameter is given once, and CASE looks at its conditions in turn.
	return "CASE WHEN (" + at + " := " + param + ") NOT LIKE '%+00:00' THEN " + at +
		" WHEN UNIX_TIMESTAMP(" + local + ") * 1000000 = TIMESTAMPDIFF(MICROSECOND, '1970-01-01', " + utc + ") THEN " + local + " ELSE " + at + " END"
}

// keeper is a column by what the catalog says it keeps.
type keeper struct {
	declared               string
	scale, seconds, length sql.NullInt64
}

func (k keeper) of(kind string) sqldb.Keep {
	switch kind {
	case "tinyint", "smallint", "mediumint", "int", "bigint", "decimal":
		return k.number
	case "float", "double":
		return k.float
	case "date":
		return k.date
	case "datetime", "timestamp":
		return k.fraction
	case "time":
		return k.time
	case "char", "varchar":
		return k.text
	case "enum", "set":
		return k.member
	case "json":
		return jsonText
	}
	return nil
}

// jsonText is a document that MySQL reads into values of its own: a number past 64 bits is a DOUBLE, and a name an
// object holds twice has its last value alone.
func jsonText(text string) (sqldb.Loss, error) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		if n, ok := token.(json.Number); ok && !exactNumber(n.String()) {
			return lost("the number %s has more digits than a JSON keeps", engine.Clip(n.String()))
		}
	}
	if engine.NameTwice([]byte(text)) {
		return lost("an object holds a name twice, of which a JSON keeps the last alone")
	}
	return sqldb.Loss{}, nil
}

// exactNumber reports a number that a 64-bit integer or a DOUBLE holds to its last digit.
func exactNumber(n string) bool {
	if _, err := strconv.ParseInt(n, 10, 64); err == nil {
		return true
	}
	if _, err := strconv.ParseUint(n, 10, 64); err == nil {
		return true
	}
	rounded, past := engine.Float(n, 64)
	return !rounded || past
}

func lost(format string, args ...any) (sqldb.Loss, error) {
	return sqldb.Loss{Cut: true, Why: fmt.Sprintf(format, args...)}, nil
}

func (k keeper) number(text string) (sqldb.Loss, error) {
	switch {
	case !engine.PastScale(text, int(k.scale.Int64)):
		return sqldb.Loss{}, nil
	case k.scale.Int64 == 0:
		return lost("%s is not a whole number, and the column's type, %s, would round it", engine.Clip(text), k.declared)
	}
	return lost("%s has more decimals than the column's type, %s, keeps", engine.Clip(text), k.declared)
}

func (k keeper) float(text string) (sqldb.Loss, error) {
	if k.scale.Valid {
		return k.number(text)
	}
	bits := 64
	if strings.HasPrefix(strings.ToLower(k.declared), "float") {
		bits = 32
	}
	rounded, _ := engine.Float(text, bits)
	return sqldb.Loss{Cut: rounded}, nil
}

func (k keeper) date(text string) (sqldb.Loss, error) {
	text = strings.TrimSpace(text)
	_, time, _ := strings.Cut(strings.Replace(text, "T", " ", 1), " ")
	if len(text) == len("20261231235959") && strings.Trim(text, "0123456789") == "" {
		time = text[len("20261231"):]
	}
	if strings.ContainsAny(time, "123456789") {
		return lost("%s has a time of day, which the column's type, %s, does not keep", engine.Clip(text), k.declared)
	}
	return sqldb.Loss{}, nil
}

func (k keeper) time(text string) (sqldb.Loss, error) {
	// A time may begin with a minus.
	if strings.LastIndexByte(text, '-') > 0 && strings.Contains(text, ":") {
		return lost("%s has a date, which the column's type, %s, does not keep", engine.Clip(text), k.declared)
	}
	return k.fraction(text)
}

func (k keeper) fraction(text string) (sqldb.Loss, error) {
	point := strings.LastIndexByte(text, '.')
	// A point before a colon stands between the parts of a date or a time.
	if point < 0 || !strings.Contains(text[:point], ":") && (point < len("202612312359") || strings.Trim(text[:point], "0123456789") != "") {
		return sqldb.Loss{}, nil
	}
	digits := text[point+1:]
	if end := strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }); end >= 0 {
		digits = digits[:end]
	}
	if int64(len(strings.TrimRight(digits, "0"))) > k.seconds.Int64 {
		return lost("%s has more digits of a second than the column's type, %s, keeps", engine.Clip(text), k.declared)
	}
	return sqldb.Loss{}, nil
}

// text is one whose spaces at the end go past the column's length: other characters there are refused by the server.
func (k keeper) text(text string) (sqldb.Loss, error) {
	most := int(k.length.Int64)
	if len(text) > most && utf8.RuneCountInString(text) > most && utf8.RuneCountInString(strings.TrimRight(text, " ")) <= most {
		return lost("the text ends in more spaces than the column's type, %s, keeps", k.declared)
	}
	return sqldb.Loss{}, nil
}

// member refuses a number that is no member: the server would store the member at that place.
func (k keeper) member(text string) (sqldb.Loss, error) {
	if text != "" && strings.Trim(text, "0123456789") == "" && !strings.Contains(k.declared, "'"+text+"'") {
		return sqldb.Loss{}, fmt.Errorf("%s is no value of %s", engine.Clip(text), engine.Clip(k.declared))
	}
	return sqldb.Loss{}, nil
}
