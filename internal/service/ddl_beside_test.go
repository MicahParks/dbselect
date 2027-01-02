package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/session"
)

// beside is a database that made the new one and did not drop the old one.
type beside struct {
	engine.DB
	err error
}

func (beside) Describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, engine.ErrCommitUnheard) {
		return nil
	}
	return dbselectv1.QueryError_builder{Message: proto.String("refused")}.Build()
}

func (b beside) ApplyDDL(context.Context, []engine.Statement) (int, error) { return 1, b.err }

// TestStaysBeside has a change that leaves the new one beside the old say that a statement stays, by which the screen
// does not say that nothing was changed.
func TestStaysBeside(t *testing.T) {
	stmts := []engine.Statement{{SQL: "add", Back: "take", Also: []int{1}}, {SQL: "drop", Also: []int{1}}, {SQL: "rename", Also: []int{1}}}
	for name, tt := range map[string]struct {
		err  error
		code connect.Code
	}{
		"refused":      {errors.New("refused"), connect.CodeInvalidArgument},
		"not answered": {engine.Alone(errors.New("gone"), func(error) bool { return false }), connect.CodeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			db := beside{err: &engine.RoutineRefused{What: "the new one stays", Err: tt.err}}
			var cerr *connect.Error
			if err := (&Service{}).applyDDL(t.Context(), &session.Conn{DB: db}, db, stmts, false); !errors.As(err, &cerr) || cerr.Code() != tt.code {
				t.Fatalf("answered %v, not %v", err, tt.code)
			}
			for _, detail := range cerr.Details() {
				msg, err := connectproto.UnmarshalErrorDetail(detail)
				if err != nil {
					t.Fatal(err)
				}
				if qe, ok := msg.(*dbselectv1.QueryError); ok && qe.GetApplied() == 1 && strings.Contains(qe.GetMessage(), "the new one stays") {
					return
				}
			}
			t.Errorf("does not say what stays: %v", cerr)
		})
	}
}
