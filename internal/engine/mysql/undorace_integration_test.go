package mysql

import (
	"os"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestUndoRace(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := open(t, server.env, false).wrap()
			enginetest.UndoRace(t, enginetest.Race{
				DB:     db,
				Schema: schema,
				Watch:  enginetest.OpenURL(t, Driver{}, enginetest.As(t, os.Getenv(server.env), "root", "dbselect")),
				ID:     "SELECT CONNECTION_ID()",
				Waits:  "information_schema.INNODB_TRX WHERE trx_state = 'LOCK WAIT' AND trx_mysql_thread_id",
			})
		})
	}
}
