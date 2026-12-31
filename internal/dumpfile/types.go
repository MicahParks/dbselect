package dumpfile

import "strings"

// Kind is what a column's values are, by the type the dump declares.
type Kind int

const (
	KindText Kind = iota
	KindInteger
	KindReal
	// KindDecimal is a number a float cannot hold every digit of.
	KindDecimal
	KindBoolean
	KindDate
	KindTimestamp
	KindTime
	KindBytes
	KindJSON
	KindArray
	KindUUID
	KindEnum
	// KindOther is a type known to be none of these, whose values are text.
	KindOther
	// KindUnknown is a type no one here knows, whose values are shown as they are written.
	KindUnknown
)

// userType is one the dump makes.
type userType struct {
	kind Kind
	// base is a domain's, and columns a composite's.
	base    string
	columns []Column
}

var postgresTypes = map[string]Kind{
	"smallint": KindInteger, "integer": KindInteger, "bigint": KindInteger, "int": KindInteger, "int2": KindInteger, "int4": KindInteger, "int8": KindInteger,
	"serial": KindInteger, "bigserial": KindInteger, "smallserial": KindInteger, "oid": KindInteger,
	"real": KindReal, "double precision": KindReal, "float4": KindReal, "float8": KindReal,
	"numeric": KindDecimal, "decimal": KindDecimal,
	"boolean": KindBoolean, "bool": KindBoolean,
	"date":      KindDate,
	"timestamp": KindTimestamp, "timestamp without time zone": KindTimestamp, "timestamp with time zone": KindTimestamp, "timestamptz": KindTimestamp,
	"time": KindTime, "time without time zone": KindTime, "time with time zone": KindTime, "timetz": KindTime, "interval": KindTime,
	"bytea": KindBytes,
	"json":  KindJSON, "jsonb": KindJSON,
	"uuid":              KindUUID,
	"character varying": KindText, "varchar": KindText, "character": KindText, "char": KindText, "bpchar": KindText, "text": KindText, "name": KindText,
	"citext": KindText, "hstore": KindOther, "ltree": KindOther, "lquery": KindOther, "ltxtquery": KindOther, "xml": KindOther, "money": KindOther,
	"bit": KindOther, "bit varying": KindOther, "varbit": KindOther,
	"inet": KindOther, "cidr": KindOther, "macaddr": KindOther, "macaddr8": KindOther,
	"point": KindOther, "line": KindOther, "lseg": KindOther, "box": KindOther, "path": KindOther, "polygon": KindOther, "circle": KindOther,
	"tsvector": KindOther, "tsquery": KindOther, "pg_lsn": KindOther, "pg_snapshot": KindOther, "txid_snapshot": KindOther, "jsonpath": KindOther,
	"xid": KindOther, "xid8": KindOther, "cid": KindOther, "tid": KindOther, "aclitem": KindOther, "pg_node_tree": KindOther,
	"int4range": KindOther, "int8range": KindOther, "numrange": KindOther, "tsrange": KindOther, "tstzrange": KindOther, "daterange": KindOther,
	"int4multirange": KindOther, "int8multirange": KindOther, "nummultirange": KindOther, "tsmultirange": KindOther, "tstzmultirange": KindOther, "datemultirange": KindOther,
	"regclass": KindOther, "regcollation": KindOther, "regconfig": KindOther, "regdictionary": KindOther, "regnamespace": KindOther, "regoper": KindOther,
	"regoperator": KindOther, "regproc": KindOther, "regprocedure": KindOther, "regrole": KindOther, "regtype": KindOther, "regdatabase": KindOther, "refcursor": KindOther,
	"int2vector": KindOther, "oidvector": KindOther, "oid8": KindDecimal,
}

var mysqlTypes = map[string]Kind{
	"tinyint": KindInteger, "smallint": KindInteger, "mediumint": KindInteger, "int": KindInteger, "integer": KindInteger, "bigint": KindInteger, "year": KindInteger,
	"boolean": KindInteger, "bool": KindInteger,
	"float": KindReal, "double": KindReal, "real": KindReal,
	"decimal": KindDecimal, "numeric": KindDecimal,
	"date": KindDate, "datetime": KindTimestamp, "timestamp": KindTimestamp, "time": KindTime,
	"char": KindText, "varchar": KindText, "tinytext": KindText, "text": KindText, "mediumtext": KindText, "longtext": KindText,
	"enum": KindEnum, "set": KindOther, "json": KindJSON, "uuid": KindUUID, "inet4": KindOther, "inet6": KindOther, "xmltype": KindOther,
	"bit": KindBytes, "binary": KindBytes, "varbinary": KindBytes, "tinyblob": KindBytes, "blob": KindBytes, "mediumblob": KindBytes, "longblob": KindBytes,
	"geometry": KindBytes, "point": KindBytes, "linestring": KindBytes, "polygon": KindBytes, "multipoint": KindBytes, "multilinestring": KindBytes,
	"multipolygon": KindBytes, "geometrycollection": KindBytes, "geomcollection": KindBytes, "vector": KindBytes,
}

// bare is a type's name without its length and in one case: "timestamp(3) without time zone" is one without time zone.
func bare(declared string) string {
	var b strings.Builder
	depth, quoted := 0, false
	for i := 0; i < len(declared); i++ {
		c := declared[i]
		switch {
		case c == '"' || c == '`':
			quoted = !quoted
		case !quoted && c == '(':
			depth++
			continue
		case !quoted && c == ')':
			depth--
			continue
		}
		if depth == 0 {
			b.WriteByte(c)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if strings.Contains(out, `"`) {
		return out
	}
	return strings.ToLower(out)
}

// kindOf is what a declared type's values are, by the types of its database and those the dump makes.
func kindOf(declared string, d dialect, user map[string]userType) Kind {
	name := bare(declared)
	if d == mysql {
		first, rest, _ := strings.Cut(name, " ")
		kind, ok := mysqlTypes[first]
		if !ok {
			if first == "national" || first == "character" || first == "long" {
				return KindText
			}
			return KindUnknown
		}
		if kind == KindInteger && first == "bigint" && strings.Contains(rest, "unsigned") {
			return KindDecimal
		}
		return kind
	}
	for range 16 {
		if strings.HasSuffix(name, "]") {
			return KindArray
		}
		if kind, ok := postgresTypes[strings.TrimPrefix(name, "pg_catalog.")]; ok {
			return kind
		}
		if strings.HasPrefix(name, "interval") {
			return KindTime
		}
		if name == `"char"` || name == `pg_catalog."char"` {
			return KindText
		}
		t, ok := user[strings.ReplaceAll(name, `"`, "")]
		if !ok {
			// A dump may quote every name, a type's own among them.
			if unquoted := strings.ReplaceAll(name, `"`, ""); unquoted != name {
				name = unquoted
				continue
			}
			// An extension's, by the name alone it is known by.
			_, last, _ := strings.Cut(name, ".")
			if kind, ok := postgresTypes[last]; ok && (last == "citext" || last == "hstore" || strings.HasPrefix(last, "l")) {
				return kind
			}
			return KindUnknown
		}
		if t.base == "" {
			return t.kind
		}
		name = bare(t.base)
	}
	return KindUnknown
}
