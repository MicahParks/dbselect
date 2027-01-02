package sqlite

import (
	"sync"
	"testing"

	"zombiezen.com/go/sqlite"
)

// TestAuthorizersStay opens and closes connections side by side: each still asks its own authorizer, whatever closes as
// it is opened.
func TestAuthorizersStay(t *testing.T) {
	t.Parallel()
	var all sync.WaitGroup
	for range 16 {
		all.Go(func() {
			for range 4000 {
				raw, err := openConn(":memory:", sqlite.OpenReadWrite)
				if err != nil {
					t.Error(err)
					return
				}
				asked := false
				err = raw.SetAuthorizer(sqlite.AuthorizeFunc(func(sqlite.Action) sqlite.AuthResult {
					asked = true
					return sqlite.AuthResultOK
				}))
				if err != nil {
					t.Error(err)
				}
				st, _, err := raw.PrepareTransient("SELECT 1")
				if err != nil {
					t.Error(err)
				} else {
					_ = st.Finalize()
				}
				if !asked {
					t.Error("a connection lost its authorizer")
				}
				if err := closeConn(raw); err != nil {
					t.Error(err)
				}
			}
		})
	}
	all.Wait()
}
