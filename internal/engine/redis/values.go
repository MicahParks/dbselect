package redis

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	goredis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const (
	// itemCap is the most of a collection's items a browse reads, and stringCap the most of a string's bytes: a
	// value past either is shown cut short and changed in the console.
	itemCap   = 1000
	stringCap = 1 << 20
)

// keyRow is one key as a row shows it.
type keyRow struct {
	name string
	typ  string
	// ttl is the seconds it has left, -1 where it never expires.
	ttl     int64
	size    int64
	hasSize bool
	value   string
	// hasValue is a value the engine reads: a string, a collection, or a JSON document.
	hasValue bool
	// whole is a value read in full, and plain one of text alone, so the browse's cell is all of it.
	whole bool
	plain bool
}

// typesOf reads each key's type and TTL. A key gone since it was found is left out.
func typesOf(ctx context.Context, c *goredis.Client, keys []string) ([]*keyRow, error) {
	pipe := c.Pipeline()
	types := make([]*goredis.StatusCmd, len(keys))
	ttls := make([]*goredis.DurationCmd, len(keys))
	for i, k := range keys {
		types[i] = pipe.Type(ctx, k)
		ttls[i] = pipe.TTL(ctx, k)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	rows := make([]*keyRow, 0, len(keys))
	for i, k := range keys {
		typ := types[i].Val()
		if typ == "none" {
			continue
		}
		ttl := int64(-1)
		if d := ttls[i].Val(); d > 0 {
			ttl = int64((d + 999_999_999) / 1_000_000_000)
		}
		rows = append(rows, &keyRow{name: k, typ: typ, ttl: ttl})
	}
	return rows, nil
}

// sizes reads each row's size, without its value.
func sizes(ctx context.Context, c *goredis.Client, rows []*keyRow) error {
	pipe := c.Pipeline()
	cmds := make([]*goredis.IntCmd, len(rows))
	for i, r := range rows {
		if verb, ok := sizeVerbs[r.typ]; ok {
			cmds[i] = goredis.NewIntCmd(ctx, verb, r.name)
			_ = pipe.Process(ctx, cmds[i])
		}
	}
	if _, err := pipe.Exec(ctx); err != nil && !isReply(err) {
		return err
	}
	for i, r := range rows {
		if cmds[i] != nil && cmds[i].Err() == nil {
			r.size, r.hasSize = cmds[i].Val(), true
		}
	}
	return nil
}

// sizeVerbs count each type's size: a string's bytes, a collection's items.
var sizeVerbs = map[string]string{
	"string": "STRLEN",
	"hash":   "HLEN",
	"list":   "LLEN",
	"set":    "SCARD",
	"zset":   "ZCARD",
	"stream": "XLEN",
}

// isReply is an error a pipeline returns for one of its commands that the server refused: the others ran.
func isReply(err error) bool {
	var reply goredis.Error
	return err != nil && (errors.As(err, &reply) || errors.Is(err, goredis.Nil))
}

// values reads each row's value as its cell shows it, up to the caps.
func values(ctx context.Context, c *goredis.Client, rows []*keyRow) error {
	if err := sizes(ctx, c, rows); err != nil {
		return err
	}
	pipe := c.Pipeline()
	cmds := make([]*goredis.Cmd, len(rows))
	for i, r := range rows {
		if args := valueArgs(r); args != nil {
			cmds[i] = pipe.Do(ctx, args...)
		}
	}
	if _, err := pipe.Exec(ctx); err != nil && !isReply(err) {
		return err
	}
	for i, r := range rows {
		if cmds[i] == nil || cmds[i].Err() != nil {
			continue
		}
		r.value, r.plain = render(r.typ, cmds[i].Val())
		r.hasValue = true
		r.whole = !r.hasSize || r.size <= capOf(r.typ)
	}
	return nil
}

func capOf(typ string) int64 {
	if typ == "string" {
		return stringCap
	}
	return itemCap
}

// valueArgs is the command that reads a row's value: whole where it is within the caps, else its first part.
func valueArgs(r *keyRow) []any {
	whole := r.hasSize && r.size <= capOf(r.typ)
	switch r.typ {
	case "string":
		if whole {
			return []any{"GET", r.name}
		}
		return []any{"GETRANGE", r.name, 0, stringCap - 1}
	case "hash":
		if whole {
			return []any{"HGETALL", r.name}
		}
		return []any{"HSCAN", r.name, 0, "COUNT", itemCap}
	case "list":
		return []any{"LRANGE", r.name, 0, itemCap - 1}
	case "set":
		if whole {
			return []any{"SMEMBERS", r.name}
		}
		return []any{"SSCAN", r.name, 0, "COUNT", itemCap}
	case "zset":
		return []any{"ZRANGE", r.name, 0, itemCap - 1, "WITHSCORES"}
	case "stream":
		return []any{"XRANGE", r.name, "-", "+", "COUNT", itemCap}
	case "ReJSON-RL":
		return []any{"JSON.GET", r.name}
	}
	return nil
}

// render is a value's reply as its cell shows it: a string's text, a collection as JSON, and a JSON document as
// its own. It reports whether every byte of it was UTF-8 text: one that was not is shown \x and hex.
func render(typ string, reply any) (string, bool) {
	r := &renderer{plain: true}
	switch typ {
	case "string":
		return r.text(reply), r.plain
	case "ReJSON-RL":
		return r.text(reply), r.plain
	case "hash":
		return r.object(pairs(scanned(reply)), false), r.plain
	case "zset":
		return r.object(pairs(reply), true), r.plain
	case "list", "set":
		items := list(scanned(reply))
		if typ == "set" {
			slices.SortFunc(items, func(a, b any) int { return cmp.Compare(r.text(a), r.text(b)) })
		}
		parts := make([]string, len(items))
		for i, item := range items {
			parts[i] = r.json(r.text(item))
		}
		return "[" + strings.Join(parts, ",") + "]", r.plain
	case "stream":
		var parts []string
		for _, entry := range list(reply) {
			e := list(entry)
			if len(e) != 2 {
				continue
			}
			parts = append(parts, `{"id":`+r.json(r.text(e[0]))+`,"fields":`+r.object(pairs(e[1]), false)+"}")
		}
		return "[" + strings.Join(parts, ",") + "]", r.plain
	}
	return r.text(reply), r.plain
}

type renderer struct {
	plain bool
}

// text is a reply's scalar as text; bytes that are not UTF-8 are \x and their hex.
func (r *renderer) text(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		if utf8.ValidString(v) {
			return v
		}
		r.plain = false
		return `\x` + hex.EncodeToString([]byte(v))
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return formatScore(v)
	case bool:
		return strconv.FormatBool(v)
	case error:
		return v.Error()
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// bytesOf are the bytes that text shows as s, where s is such.
func bytesOf(s string) (string, bool) {
	digits, ok := strings.CutPrefix(s, `\x`)
	if !ok {
		return "", false
	}
	b, err := hex.DecodeString(digits)
	if err != nil || utf8.Valid(b) || hex.EncodeToString(b) != digits {
		return "", false
	}
	return string(b), true
}

func (r *renderer) json(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// object is name and value pairs as a JSON object in their order: a hash's fields sorted by name, a sorted set's
// members and their scores in rank order.
func (r *renderer) object(kv [][2]any, scores bool) string {
	if !scores {
		slices.SortFunc(kv, func(a, b [2]any) int { return cmp.Compare(r.text(a[0]), r.text(b[0])) })
	}
	parts := make([]string, len(kv))
	for i, p := range kv {
		value := r.json(r.text(p[1]))
		if scores {
			value = scoreJSON(p[1])
		}
		parts[i] = r.json(r.text(p[0])) + ":" + value
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// scanned is a reply's items, HSCAN's and SSCAN's taken from beside their cursor.
func scanned(reply any) any {
	if l := list(reply); len(l) == 2 {
		if _, ok := l[0].(string); ok {
			if items, ok := l[1].([]any); ok {
				return items
			}
		}
	}
	return reply
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

// pairs reads a reply of names and values: a RESP3 map, an array of two-item arrays, or a flat array.
func pairs(v any) [][2]any {
	var out [][2]any
	switch v := v.(type) {
	case map[any]any:
		for k, val := range v {
			out = append(out, [2]any{k, val})
		}
	case []any:
		if len(v) > 0 {
			if _, nested := v[0].([]any); nested {
				for _, p := range v {
					if p := list(p); len(p) == 2 {
						out = append(out, [2]any{p[0], p[1]})
					}
				}
				return out
			}
		}
		for i := 0; i+1 < len(v); i += 2 {
			out = append(out, [2]any{v[i], v[i+1]})
		}
	}
	return out
}

// formatScore is a score as Redis writes it: the shortest text that reads back as the number, and inf and -inf.
func formatScore(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// scoreJSON is a score as a JSON number, or the text "inf" and "-inf", which JSON has no number for.
func scoreJSON(v any) string {
	var f float64
	switch v := v.(type) {
	case float64:
		f = v
	case int64:
		f = float64(v)
	case string:
		parsed, err := strconv.ParseFloat(v, 64)
		if err != nil {
			b, _ := json.Marshal(v)
			return string(b)
		}
		f = parsed
	}
	s := formatScore(f)
	if s == "inf" || s == "-inf" {
		return `"` + s + `"`
	}
	return s
}

// cells are a row's cells in the table's column order.
func (r *keyRow) cells() []*dbselectv1.Cell {
	null := func() *dbselectv1.Cell { return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build() }
	text := func(s string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(s)}.Build() }
	name, _ := render("string", r.name)
	out := []*dbselectv1.Cell{text(name), text(r.typ), null(), null(), null()}
	if r.ttl >= 0 {
		out[2] = text(strconv.FormatInt(r.ttl, 10))
	}
	if r.hasSize {
		out[3] = text(strconv.FormatInt(r.size, 10))
	}
	if r.hasValue {
		out[4] = text(r.value)
	}
	return out
}
