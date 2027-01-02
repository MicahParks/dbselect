package mysql

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// retype is a column's type and the one it is given.
type retype struct {
	from, to columnType
	// table and column are their collations: a new type of text keeps the column's, unless it names one.
	table, column string
}

// columnType is a type as MODIFY COLUMN takes it, its synonyms and defaults written one way.
type columnType struct {
	base string
	// size is the first number in its parentheses, and args all of them.
	size   int
	args   string
	labels []string
	rest   string
}

var typeSynonyms = map[string]string{
	"integer": "int", "int4": "int", "int8": "bigint", "int2": "smallint", "int1": "tinyint", "int3": "mediumint", "middleint": "mediumint",
	"bool": "tinyint", "boolean": "tinyint", "dec": "decimal", "numeric": "decimal", "fixed": "decimal", "real": "double", "float8": "double", "float4": "float",
	"character": "char",
}

// defaultSizes are what a type without a number in parentheses has.
var defaultSizes = map[string]string{"char": "1", "binary": "1", "bit": "1", "decimal": "10,0"}

func parseType(text string) columnType {
	words := attributes(strings.TrimSpace(text))
	if len(words) == 0 {
		return columnType{}
	}
	word, args, _ := strings.Cut(words[0], "(")
	rest := words[1:]
	if args == "" && len(rest) > 0 && strings.HasPrefix(rest[0], "(") {
		args, rest = rest[0][1:], rest[1:]
	}
	t := columnType{base: strings.ToLower(word), args: strings.ReplaceAll(strings.TrimSuffix(args, ")"), " ", ""), rest: strings.ToLower(strings.Join(rest, " "))}
	if s, ok := typeSynonyms[t.base]; ok {
		t.base = s
	}
	switch t.base {
	case "enum", "set":
		t.labels, t.args = enumLabels(t.base+"("+args), ""
	case "double":
		t.rest = strings.TrimSpace(strings.TrimPrefix(t.rest, "precision"))
	case "tinyint", "smallint", "mediumint", "int", "bigint", "year":
		// The number is a width to show it in.
		t.args = ""
	case "decimal":
		if t.args != "" && !strings.Contains(t.args, ",") {
			t.args += ",0"
		}
	}
	if t.args == "" {
		t.args = defaultSizes[t.base]
	}
	if t.args == "0" {
		t.args = ""
	}
	first, _, _ := strings.Cut(t.args, ",")
	t.size, _ = strconv.Atoi(first)
	return t
}

func (r *dependencyReader) retype(ctx context.Context, details *dbselectv1.RelationDetails, column string) (retype, error) {
	t := retype{to: parseType(r.q.Change.DataType)}
	for _, c := range details.GetColumns() {
		if c.GetName() == column {
			t.from = parseType(c.GetDataType())
		}
	}
	err := r.db.QueryRowContext(ctx, collationsSQL, details.GetSchema(), details.GetName(), column).Scan(&t.table, &t.column)
	if err != nil {
		return t, fmt.Errorf("failed to read the column's collation: %w", err)
	}
	if t.column != "" && takesCharset(r.q.Change.DataType) {
		t.table = t.column
	}
	return t, nil
}

// recollates is a new type that takes another collation than the column has.
func (t retype) recollates() bool { return t.column != "" && t.column != t.table }

// same is a new type that changes nothing.
func (t retype) same() bool {
	return !t.recollates() && t.from.base == t.to.base && t.from.args == t.to.args && t.from.rest == t.to.rest && slices.Equal(t.from.labels, t.to.labels)
}

// alike is a new type whose values a view reads as it read the old ones'.
func (t retype) alike() bool {
	category := categoryOf(t.from.base)
	return category == categoryOf(t.to.base) && category != dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER && !t.recollates()
}

// keeps is a new type a foreign key on either side of it lets the column take: the same one, a list of labels made
// longer at its end, and on MySQL a longer VARCHAR whose length still takes as many bytes to write.
func (t retype) keeps(mariaDB bool) bool {
	if t.same() {
		return true
	}
	if t.from.base != t.to.base || t.from.rest != t.to.rest || t.recollates() {
		return false
	}
	switch t.from.base {
	case "enum", "set":
		return len(t.from.labels) <= len(t.to.labels) && slices.Equal(t.from.labels, t.to.labels[:len(t.from.labels)])
	case "varchar", "varbinary":
		width := 1
		if t.from.base == "varchar" {
			width = collationBytes(t.table)
		}
		return !mariaDB && t.from.size <= t.to.size && (t.from.size*width > 255) == (t.to.size*width > 255)
	}
	return false
}

// long is a type an index takes only the first characters of.
func (t retype) long() bool { return long(t.to.base) || t.to.base == "json" }

func long(base string) bool {
	return strings.HasSuffix(base, "text") || strings.HasSuffix(base, "blob")
}

var spatialTypes = []string{"geometry", "point", "linestring", "polygon", "multipoint", "multilinestring", "multipolygon", "geometrycollection", "geomcollection"}

// maxIndexBytes is what InnoDB's index holds of a row in the format it has by default.
const maxIndexBytes = 3072

// indexed reports whether an index of the column takes its new type. MariaDB cuts a value too long for an index, or
// keeps its hash, but for a primary key's.
func (t retype) indexed(x tableIndex, details *dbselectv1.RelationDetails, column string, mariaDB bool) bool {
	at := slices.IndexFunc(x.parts, func(p indexPart) bool { return strings.EqualFold(p.column, column) })
	switch {
	case at < 0:
		return true
	case x.method == "FULLTEXT":
		return strings.HasSuffix(t.to.base, "char") || strings.HasSuffix(t.to.base, "text")
	case x.method == "SPATIAL":
		return slices.Contains(spatialTypes, t.to.base)
	case mariaDB && x.name != "PRIMARY" && (x.unique || len(x.parts) == 1):
		// It cuts the one short, and keeps the other as a hash.
		return true
	case !mariaDB && (t.to.base == "json" || slices.Contains(spatialTypes, t.to.base)):
		return false
	case (!mariaDB || x.name == "PRIMARY") && t.long() && x.parts[at].prefix == 0:
		return false
	}
	total := 0
	for i, p := range x.parts {
		of := t.to
		if i != at {
			for _, c := range details.GetColumns() {
				if strings.EqualFold(c.GetName(), p.column) {
					of = parseType(c.GetDataType())
				}
			}
		}
		total += of.bytes(p.prefix, collationBytes(t.table))
	}
	return total <= maxIndexBytes
}

// bytes is what an index holds of a value: of its first characters alone where prefix is set.
func (t columnType) bytes(prefix, width int) int {
	size := t.size
	if prefix > 0 {
		size = prefix
	} else {
		switch t.base {
		case "tinytext", "tinyblob":
			return 255
		case "text", "mediumtext", "longtext", "json", "blob", "mediumblob", "longblob":
			return 1 << 16
		}
	}
	switch t.base {
	case "char", "varchar", "tinytext", "text", "mediumtext", "longtext":
		return size * width
	case "binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob":
		return size
	case "tinyint", "year":
		return 1
	case "smallint", "enum":
		return 2
	case "mediumint", "date", "time":
		return 3
	case "int", "float", "timestamp":
		return 4
	}
	return 8
}

// collationBytes is the most a character takes in a collation's character set.
func collationBytes(collation string) int {
	set, _, _ := strings.Cut(collation, "_")
	switch set {
	case "utf8mb4", "utf16", "utf16le", "utf32", "gb18030":
		return 4
	case "utf8", "utf8mb3", "ujis", "eucjpms":
		return 3
	case "ucs2", "gbk", "gb2312", "big5", "sjis", "cp932", "euckr":
		return 2
	}
	return 1
}
