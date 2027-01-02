package enginetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

// Alone is a change that commits itself: a statement of an engine whose schema changes are in no transaction, or a
// request of one that holds none.
type Alone struct {
	Driver engine.Driver
	URL    string
	// Run makes the thing of that name, and There reports it.
	Run   func(ctx context.Context, db engine.DB, name string) error
	There func(t *testing.T, direct engine.DB, name string) bool
	// Sent reports what a client sends that makes it, where its name is not enough.
	Sent func(sent []byte, name string) bool
	// Waits is an engine that waits for a statement its login may not stop, as long as the connection lasts.
	Waits bool
}

var aloneNames atomic.Int64

// AloneHeard checks that a change that commits itself is not said to have failed where its answer is late, lost, or
// never comes, and that its words say what is so.
func AloneHeard(t *testing.T, a Alone) {
	direct := OpenURL(t, a.Driver, a.URL)
	for what, held := range map[string]heldAnswer{"answered late": late, "whose connection is lost": lost, "never answered": silent} {
		for _, limited := range []bool{true, false} {
			if held == silent && (!limited || a.Waits) {
				continue
			}
			t.Run(fmt.Sprintf("%s, its time over %v", what, limited), func(t *testing.T) {
				t.Parallel()
				name := fmt.Sprintf("alone_%d", aloneNames.Add(1))
				h := &holding{sent: func(sent []byte) bool {
					if a.Sent != nil {
						return a.Sent(sent, name)
					}
					return bytes.Contains(bytes.ToLower(sent), []byte(name))
				}}
				db := OpenURL(t, a.Driver, h.before(t, a.URL))
				ctx, over := context.WithCancel(t.Context())
				defer over()
				seen := false
				h.hold(held, 0, func() {
					seen = true
					if limited {
						over()
					}
				})
				began := time.Now()
				err := a.Run(ctx, db, name)
				took := time.Since(began).Round(time.Second / 10)
				if !seen {
					t.Fatalf("it was not seen: %v", err)
				}
				there := a.There(t, direct, name)
				t.Logf("after %s, there %v: %v", took, there, err)
				switch {
				case err == nil && !there:
					t.Error("it is said to be there, and is not")
				case err != nil && there && !errors.Is(err, engine.ErrCommitUnheard):
					t.Error("it is there, and is not said to be, or that it may be")
				}
				if took > 40*time.Second {
					t.Errorf("it took %s", took)
				}
			})
		}
	}
}

// AloneDDL is an Alone of a CREATE TABLE, whose name create takes by %s.
func AloneDDL(driver engine.Driver, url, schema, create string, named func(name string) string) Alone {
	return Alone{Driver: driver, URL: url,
		Run: func(ctx context.Context, db engine.DB, name string) error {
			_, err := db.(engine.DDLApplier).ApplyDDL(ctx, []engine.Statement{engine.DDL(fmt.Sprintf(create, name))})
			return err
		},
		There: func(t *testing.T, direct engine.DB, name string) bool {
			t.Helper()
			ctx := context.WithoutCancel(t.Context())
			_, err := direct.Relation(ctx, schema, named(name))
			if err != nil && !errors.Is(err, engine.ErrRelationNotFound) {
				t.Fatal(err)
			}
			_, _ = direct.(engine.DDLApplier).ApplyDDL(ctx, []engine.Statement{engine.DDL("DROP TABLE " + name)})
			return err == nil
		},
	}
}
