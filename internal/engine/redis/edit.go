package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	goredis "github.com/redis/go-redis/v9"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// guard is a key's state a planned command needs before the commit, which Apply checks under WATCH: a planned
// Statement's SQL holds its guards, a line each, the word and then the key as quote writes it, since a name may hold
// any byte, a line's end among them.
type guard string

const (
	mustExist guard = "exists"
	mustBeNew guard = "absent"
)

func (g guard) on(key string) string {
	return string(g) + " " + quote(key)
}

type guarded struct {
	guard guard
	key   string
}

// guardsOf reads a planned statement's guards.
func guardsOf(st engine.Statement) ([]guarded, error) {
	var out []guarded
	for line := range strings.Lines(st.SQL) {
		words, err := split(line)
		if err != nil || len(words) != 2 {
			return nil, fmt.Errorf("a planned command's guard cannot be read: %q", line)
		}
		out = append(out, guarded{guard: guard(words[0]), key: words[1]})
	}
	return out, nil
}

// creates are the verbs a plan makes a key with.
var creates = []string{"SET", "HSET", "RPUSH", "SADD", "ZADD", "XADD", "JSON.SET"}

// Plan writes a table's changes as the commands Apply runs in one MULTI/EXEC, after a SELECT of their database:
// each delete a DEL, each update its value rewritten, its TTL set, and its key renamed, in that order, and each
// insert its key made by its type's command. A rewrite of a collection deletes it and makes it again, its expiry
// kept.
func (d *DB) Plan(ctx context.Context, schema, name string, c engine.Changes) ([]engine.Statement, error) {
	index, err := d.schemaIndex(schema, name)
	if err != nil {
		return nil, err
	}
	client := d.client(index)
	if err := textual(ctx, client, c); err != nil {
		return nil, err
	}
	stmts := []engine.Statement{statement("", "", "SELECT", strconv.Itoa(index))}
	for _, k := range c.Deletes {
		key, err := keyOf(k)
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, statement(mustExist, key, "DEL", key))
	}
	for _, u := range c.Updates {
		planned, err := planUpdate(ctx, client, u)
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, planned...)
	}
	for _, n := range c.Inserts {
		planned, err := planInsert(n)
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, planned...)
	}
	return stmts, nil
}

// textual refuses a change to a key whose name is not text: its row shows \x and the name's hex, which a change would
// take for the name of another key.
func textual(ctx context.Context, c *goredis.Client, changes engine.Changes) error {
	rows := slices.Clone(changes.Deletes)
	for _, u := range changes.Updates {
		rows = append(rows, u.GetKey())
	}
	for _, k := range rows {
		shown, err := keyOf(k)
		if err != nil {
			return err
		}
		name, ok := bytesOf(shown)
		if !ok {
			continue
		}
		n, err := c.Exists(ctx, name).Result()
		if err != nil {
			return err
		}
		if n > 0 {
			return refused("the name of the key %s holds bytes that are not text: change it in the console", quote(name))
		}
	}
	return nil
}

func keyOf(k *dbselectv1.RowKey) (string, error) {
	cells := k.GetCells()
	if len(cells) != 1 || cells[0].GetIsNull() {
		return "", refused("a row is found by its key alone")
	}
	return cells[0].GetText(), nil
}

// changesOf reads a row's cells by column, refusing one the table lacks.
func changesOf(changes []*dbselectv1.CellChange) (map[string]*dbselectv1.Cell, error) {
	out := map[string]*dbselectv1.Cell{}
	for _, ch := range changes {
		if !slices.Contains(columnNames, ch.GetColumn()) {
			return nil, refused("the keys table has no column %s", ch.GetColumn())
		}
		out[ch.GetColumn()] = ch.GetValue()
	}
	// A row's size is its value's: a NULL, which the insert drawer sends for a column it locks, is none given.
	if cell, ok := out[colSize]; ok {
		if !cell.GetIsNull() {
			return nil, refused("a key's size is its value's")
		}
		delete(out, colSize)
	}
	return out, nil
}

func planUpdate(ctx context.Context, c *goredis.Client, u *dbselectv1.RowUpdate) ([]engine.Statement, error) {
	key, err := keyOf(u.GetKey())
	if err != nil {
		return nil, err
	}
	changes, err := changesOf(u.GetChanges())
	if err != nil {
		return nil, err
	}
	found, err := typesOf(ctx, c, []string{key})
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, refused("the key %s is gone, so nothing was changed", quote(key))
	}
	row := found[0]
	if cell, ok := changes[colType]; ok && cell.GetText() != row.typ {
		return nil, refused("a key's type is changed by deleting it and inserting it anew")
	}
	var cmds [][]string
	if cell, ok := changes[colValue]; ok {
		if err := values(ctx, c, found); err != nil {
			return nil, err
		}
		switch {
		case row.typ == "stream":
			return nil, refused("a stream is appended to in the console, by XADD")
		case !row.whole:
			return nil, refused("%s holds more than a browse shows: change it in the console", quote(key))
		case !row.plain:
			return nil, refused("%s holds bytes that are not text: change it in the console", quote(key))
		}
		if row.typ == "string" {
			if cell.GetIsNull() {
				return nil, refused("a key holds a value: delete it instead")
			}
			cmds = append(cmds, []string{"SET", key, cell.GetText(), "KEEPTTL"})
		} else {
			made, err := create(key, row.typ, cell)
			if err != nil {
				return nil, err
			}
			cmds = append(cmds, []string{"DEL", key})
			cmds = append(cmds, made...)
			if _, ttl := changes[colTTL]; !ttl && row.ttl >= 0 && row.typ != "ReJSON-RL" {
				at, err := c.PExpireTime(ctx, key).Result()
				if err != nil {
					return nil, err
				}
				cmds = append(cmds, []string{"PEXPIREAT", key, strconv.FormatInt(at.Milliseconds(), 10)})
			}
		}
		if row.typ == "ReJSON-RL" {
			cmds = cmds[len(cmds)-1:]
		}
	}
	if cell, ok := changes[colTTL]; ok {
		expire, err := expiry(key, cell)
		if err != nil {
			return nil, err
		}
		cmds = append(cmds, expire)
	}
	renamed := ""
	if cell, ok := changes[colKey]; ok && cell.GetText() != key {
		if cell.GetIsNull() || cell.GetText() == "" {
			return nil, refused("a key needs a name")
		}
		renamed = cell.GetText()
		cmds = append(cmds, []string{"RENAMENX", key, renamed})
	}
	stmts := make([]engine.Statement, len(cmds))
	for i, cmd := range cmds {
		stmts[i] = statement("", "", cmd...)
	}
	if len(stmts) > 0 {
		stmts[0].SQL = mustExist.on(key)
		if renamed != "" {
			last := &stmts[len(stmts)-1]
			last.SQL = strings.TrimPrefix(last.SQL+"\n"+mustBeNew.on(renamed), "\n")
		}
	}
	return stmts, nil
}

// expiry is the command that sets a key's TTL from its cell: a count of seconds, or NULL for none.
func expiry(key string, cell *dbselectv1.Cell) ([]string, error) {
	if cell.GetIsNull() {
		return []string{"PERSIST", key}, nil
	}
	n, err := strconv.ParseInt(strings.TrimSpace(cell.GetText()), 10, 64)
	if err != nil || n < 1 {
		return nil, refused("a TTL is a count of seconds from 1, or NULL for none: not %q", cell.GetText())
	}
	return []string{"EXPIRE", key, strconv.FormatInt(n, 10)}, nil
}

func planInsert(n *dbselectv1.NewRow) ([]engine.Statement, error) {
	values, err := changesOf(n.GetValues())
	if err != nil {
		return nil, err
	}
	keyCell, ok := values[colKey]
	if !ok || keyCell.GetIsNull() || keyCell.GetText() == "" {
		return nil, refused("a new key needs a name")
	}
	key := keyCell.GetText()
	typ := "string"
	if cell, ok := values[colType]; ok && !cell.GetIsNull() && cell.GetText() != "" {
		typ = cell.GetText()
	}
	value, ok := values[colValue]
	if !ok || value.GetIsNull() {
		return nil, refused("a new key needs a value")
	}
	cmds, err := create(key, typ, value)
	if err != nil {
		return nil, err
	}
	if cell, ok := values[colTTL]; ok && !cell.GetIsNull() {
		expire, err := expiry(key, cell)
		if err != nil {
			return nil, err
		}
		cmds = append(cmds, expire)
	}
	stmts := make([]engine.Statement, len(cmds))
	for i, cmd := range cmds {
		stmts[i] = statement("", "", cmd...)
	}
	stmts[0].SQL = mustBeNew.on(key)
	return stmts, nil
}

// create is the commands that make a key of typ holding a value as its cell shows it: a string's text; a hash as
// a JSON object of its fields; a list or a set as a JSON array; a sorted set as an object of members and their
// scores; a stream as an array of entries, each {"id", "fields"}, an id left out taking the next; and a JSON
// document as itself.
func create(key, typ string, cell *dbselectv1.Cell) ([][]string, error) {
	text := cell.GetText()
	if typ == "string" {
		return [][]string{{"SET", key, text}}, nil
	}
	if typ == "ReJSON-RL" {
		if !json.Valid([]byte(text)) {
			return nil, refused("a JSON document's value is JSON")
		}
		return [][]string{{"JSON.SET", key, "$", text}}, nil
	}
	parsed, err := engine.DecodeOrdered([]byte(text))
	if err != nil {
		return nil, refused("a %s's value is JSON: %v", typ, err)
	}
	empty := func() error { return refused("Redis keeps no empty %s: delete the key instead", typ) }
	switch typ {
	case "hash", "zset":
		o, ok := parsed.(engine.Object)
		if !ok {
			return nil, refused("a %s's value is a JSON object", typ)
		}
		if len(o) == 0 {
			return nil, empty()
		}
		cmd := []string{"HSET", key}
		if typ == "zset" {
			cmd[0] = "ZADD"
		}
		for _, f := range o {
			if typ == "zset" {
				score, err := scoreOf(f.Value)
				if err != nil {
					return nil, err
				}
				cmd = append(cmd, score, f.Key)
				continue
			}
			v, err := scalar(f.Value)
			if err != nil {
				return nil, err
			}
			cmd = append(cmd, f.Key, v)
		}
		return [][]string{cmd}, nil
	case "list", "set":
		a, ok := parsed.([]any)
		if !ok {
			return nil, refused("a %s's value is a JSON array", typ)
		}
		if len(a) == 0 {
			return nil, empty()
		}
		cmd := []string{"RPUSH", key}
		if typ == "set" {
			cmd[0] = "SADD"
		}
		for _, item := range a {
			v, err := scalar(item)
			if err != nil {
				return nil, err
			}
			cmd = append(cmd, v)
		}
		return [][]string{cmd}, nil
	case "stream":
		a, ok := parsed.([]any)
		if !ok || len(a) == 0 {
			return nil, refused(`a stream's value is a JSON array of entries, each {"id", "fields"}`)
		}
		var cmds [][]string
		for _, entry := range a {
			e, ok := entry.(engine.Object)
			fields, isObject := e.Get("fields").(engine.Object)
			if !ok || !isObject || len(fields) == 0 {
				return nil, refused(`a stream's entry is {"id", "fields"}, its fields an object of at least one`)
			}
			id := e.String("id")
			if id == "" {
				id = "*"
			}
			cmd := []string{"XADD", key, id}
			for _, f := range fields {
				v, err := scalar(f.Value)
				if err != nil {
					return nil, err
				}
				cmd = append(cmd, f.Key, v)
			}
			cmds = append(cmds, cmd)
		}
		return cmds, nil
	}
	return nil, refused("a key of type %s is made in the console", typ)
}

// scalar is a JSON value as a field's, an item's, or a member's text: a string as itself, a number or a boolean
// as written.
func scalar(v any) (string, error) {
	switch v := v.(type) {
	case string:
		return v, nil
	case json.Number:
		return v.String(), nil
	case bool:
		return strconv.FormatBool(v), nil
	}
	return "", refused("a value inside a key is text, a number, or a boolean")
}

// scoreOf is a sorted set's score: a JSON number, or "inf", "+inf", or "-inf".
func scoreOf(v any) (string, error) {
	switch v := v.(type) {
	case json.Number:
		return v.String(), nil
	case string:
		switch strings.ToLower(v) {
		case "inf", "+inf", "-inf":
			return strings.ToLower(v), nil
		}
	}
	return "", refused("a member's score is a number, or \"inf\" or \"-inf\"")
}

// Apply runs the planned commands in one MULTI/EXEC on their database, once their guards hold: each key a change
// finds exists, and each it makes does not, read under WATCH, so a key changed before EXEC takes the commit back.
// Redis queues every command before running any, so the commit runs whole or, where a guard fails or a watched key
// changed, not at all.
func (d *DB) Apply(ctx context.Context, stmts []engine.Statement) error {
	if len(stmts) < 2 || len(stmts[0].Args) != 2 || stmts[0].Args[0].GetText() != "SELECT" {
		return errors.New("nothing to change")
	}
	index, err := strconv.Atoi(stmts[0].Args[1].GetText())
	if err != nil {
		return err
	}
	stmts = stmts[1:]
	guards := make([][]guarded, len(stmts))
	var watched []string
	for i, st := range stmts {
		if guards[i], err = guardsOf(st); err != nil {
			return err
		}
		for _, g := range guards[i] {
			watched = append(watched, g.key)
		}
	}
	err = d.client(index).Watch(ctx, func(tx *goredis.Tx) error {
		if err := holds(ctx, tx, stmts, guards, watched); err != nil {
			return err
		}
		return engine.Commit(ctx, func(ctx context.Context) error {
			_, err := tx.TxPipelined(ctx, func(p goredis.Pipeliner) error {
				for _, st := range stmts {
					args := make([]any, len(st.Args))
					for i, a := range st.Args {
						args[i] = a.GetText()
					}
					p.Do(ctx, args...)
				}
				return nil
			})
			return err
		}, func(err error) bool { return errors.As(err, new(goredis.Error)) })
	}, watched...)
	if errors.Is(err, goredis.TxFailedErr) {
		return refused("a key changed while the commit was applied, so nothing was changed")
	}
	return err
}

// holds checks each guard against the keys as the commands before it leave them.
func holds(ctx context.Context, tx *goredis.Tx, stmts []engine.Statement, guards [][]guarded, watched []string) error {
	exists := map[string]bool{}
	if len(watched) > 0 {
		pipe := tx.Pipeline()
		cmds := make([]*goredis.IntCmd, len(watched))
		for i, k := range watched {
			cmds[i] = pipe.Exists(ctx, k)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return err
		}
		for i, k := range watched {
			exists[k] = cmds[i].Val() == 1
		}
	}
	for i, st := range stmts {
		for _, g := range guards[i] {
			switch g.guard {
			case mustExist:
				if !exists[g.key] {
					return refused("%s found no key %s, so nothing was changed", st.Display, quote(g.key))
				}
			case mustBeNew:
				if exists[g.key] {
					return refused("%s: the key %s exists already, so nothing was changed", st.Display, quote(g.key))
				}
			}
		}
		verb := st.Args[0].GetText()
		key := st.Args[min(1, len(st.Args)-1)].GetText()
		switch {
		case verb == "DEL":
			exists[key] = false
		case verb == "RENAMENX":
			exists[key], exists[st.Args[2].GetText()] = false, true
		case slices.Contains(creates, verb):
			exists[key] = true
		}
	}
	return nil
}
