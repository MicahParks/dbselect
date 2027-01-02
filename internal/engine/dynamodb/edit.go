package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// transactionLimit is the most statements ExecuteTransaction takes.
const transactionLimit = 100

func (*DB) RemovesFields() {}

// statement is PartiQL being built: its text with a ? a value, the values, and the text shown with each inlined.
type statement struct {
	sql, display strings.Builder
	args         []types.AttributeValue
}

func (s *statement) text(t string) {
	s.sql.WriteString(t)
	s.display.WriteString(t)
}

func (s *statement) value(v types.AttributeValue) {
	s.sql.WriteString("?")
	s.display.WriteString(literal(v))
	s.args = append(s.args, v)
}

// done is the statement as Plan returns it, each argument the value in DynamoDB's JSON, so Apply sends it as it was
// read, its kind included.
func (s *statement) done() engine.Statement {
	args := make([]*dbselectv1.Cell, len(s.args))
	for i, v := range s.args {
		args[i] = dbselectv1.Cell_builder{Text: proto.String(string(wire(v)))}.Build()
	}
	return engine.Statement{SQL: s.sql.String(), Args: args, Display: s.display.String()}
}

// where matches one item by the table's key. An UPDATE of an item that is not there is refused; a DELETE of one
// deletes nothing and refuses nothing, whatever else its WHERE holds, on DynamoDB Local.
func (s *statement) where(t *table, key *dbselectv1.RowKey) error {
	if err := engine.CheckKey(t.key(), key); err != nil {
		return err
	}
	cells := key.GetCells()
	if len(cells) != len(t.key()) {
		return fmt.Errorf("%w: a row's key is %s", errInvalid, strings.Join(t.key(), " and "))
	}
	for i, name := range t.key() {
		if i == 0 {
			s.text(" WHERE ")
		} else {
			s.text(" AND ")
		}
		v, err := valueOf(t.kindsOf(name), cells[i])
		if err != nil {
			return err
		}
		s.text(quote(name) + " = ")
		s.value(v)
	}
	return nil
}

// Plan renders a table's changes as PartiQL: a DELETE and an UPDATE by the key, and an INSERT, which DynamoDB
// refuses where the key is taken. A change whose value is absent removes the attribute.
func (d *DB) Plan(ctx context.Context, schema, name string, c engine.Changes) ([]engine.Statement, error) {
	t, err := d.table(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	var out []engine.Statement
	for _, key := range c.Deletes {
		var s statement
		s.text("DELETE FROM " + quote(t.name))
		if err := s.where(t, key); err != nil {
			return nil, err
		}
		out = append(out, s.done())
	}
	for _, u := range c.Updates {
		if len(u.GetChanges()) == 0 {
			return nil, fmt.Errorf("%w: an update needs at least one change", errInvalid)
		}
		var s statement
		s.text("UPDATE " + quote(t.name))
		for _, change := range u.GetChanges() {
			column := change.GetColumn()
			if slices.Contains(t.key(), column) {
				return nil, fmt.Errorf("%w: %s is the table's key, which DynamoDB changes for no item: delete the item and insert it anew", errInvalid, column)
			}
			v, err := valueOf(t.kindsOf(column), change.GetValue())
			if err != nil {
				return nil, err
			}
			if v == nil {
				s.text(" REMOVE " + quote(column))
				continue
			}
			s.text(" SET " + quote(column) + " = ")
			s.value(v)
		}
		if err := s.where(t, u.GetKey()); err != nil {
			return nil, err
		}
		out = append(out, s.done())
	}
	for _, row := range c.Inserts {
		var s statement
		s.text("INSERT INTO " + quote(t.name) + " VALUE {")
		set := map[string]bool{}
		first := true
		for _, cell := range row.GetValues() {
			v, err := valueOf(t.kindsOf(cell.GetColumn()), cell.GetValue())
			if err != nil {
				return nil, err
			}
			if v == nil {
				continue
			}
			if !first {
				s.text(", ")
			}
			first = false
			s.text(stringLiteral(cell.GetColumn()) + ": ")
			s.value(v)
			set[cell.GetColumn()] = true
		}
		s.text("}")
		for _, k := range t.key() {
			if !set[k] {
				return nil, fmt.Errorf("%w: a new item needs its key, %s", errInvalid, strings.Join(t.key(), " and "))
			}
		}
		out = append(out, s.done())
	}
	return out, nil
}

// Apply runs the statements in one ExecuteTransaction, which keeps all of them or none.
func (d *DB) Apply(ctx context.Context, stmts []engine.Statement) error {
	if len(stmts) > transactionLimit {
		return fmt.Errorf("%w: a DynamoDB transaction holds at most %d changes, and this commit has %d: commit them in parts", errInvalid, transactionLimit, len(stmts))
	}
	statements := make([]types.ParameterizedStatement, len(stmts))
	for i, st := range stmts {
		params := make([]types.AttributeValue, len(st.Args))
		for j, arg := range st.Args {
			v, err := unwire([]byte(arg.GetText()))
			if err != nil {
				return err
			}
			params[j] = v
		}
		statements[i] = types.ParameterizedStatement{Statement: &st.SQL, Parameters: params}
	}
	return engine.Commit(ctx, func(ctx context.Context) error {
		_, err := d.client.ExecuteTransaction(ctx, &dynamodb.ExecuteTransactionInput{TransactStatements: statements})
		return err
	}, func(err error) bool {
		// The client asks again under one token, and this answers it while the first is still at work.
		_, working := errors.AsType[*types.TransactionInProgressException](err)
		return !working && describe(err) != nil
	})
}
