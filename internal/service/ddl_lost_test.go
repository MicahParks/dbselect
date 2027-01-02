package service

import (
	"context"
	"database/sql/driver"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/session"
)

// losing is a database whose connection is lost at a statement.
type losing struct {
	engine.DB
	at int
}

func (losing) Describe(error) *dbselectv1.QueryError { return nil }

func (l losing) ApplyDDL(context.Context, []engine.Statement) (int, error) {
	return l.at, driver.ErrBadConn
}

// TestLostMidway has a connection lost between a table's changes say which of them stay.
func TestLostMidway(t *testing.T) {
	change := dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Changes: []*dbselectv1.TableChange{{}, {}, {}}}.Build()}.Build()
	stmts := []engine.Statement{{SQL: "a"}, {SQL: "b", Change: 1}, {SQL: "c", Change: 2}}
	for name, test := range map[string]struct {
		at   int
		want int
	}{
		"at the first": {0, 0},
		"at the third": {2, 2},
	} {
		t.Run(name, func(t *testing.T) {
			db := losing{at: test.at}
			err := (&Service{}).applyDDL(t.Context(), &session.Conn{DB: db}, db, stmts, false)
			said := 0
			cerr, ok := appliedError(err, []*dbselectv1.SchemaChange{change}, stmts).(*connect.Error)
			if !ok {
				t.Fatal(err)
			}
			for _, detail := range cerr.Details() {
				msg, err := connectproto.UnmarshalErrorDetail(detail)
				if err != nil {
					t.Fatal(err)
				}
				if applied, ok := msg.(*dbselectv1.ChangesApplied); ok {
					said = len(applied.GetChanges())
				}
			}
			if said != test.want {
				t.Errorf("%d changes stay, want %d: %v", said, test.want, cerr)
			}
		})
	}
}
