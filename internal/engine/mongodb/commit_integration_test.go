package mongodb

import (
	"bytes"
	"net/url"
	"os"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCommitHeard(t *testing.T) {
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s is not set", env)
	}
	t.Parallel()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	settings := u.Query()
	settings.Set("directConnection", "true")
	u.RawQuery = settings.Encode()
	db := enginetest.OpenURL(t, Driver{}, raw)
	const drop = "db.commit_heard.drop()"
	enginetest.Exec(t, db, drop, `db.createCollection("commit_heard")`)
	t.Cleanup(func() { enginetest.Exec(t, db, drop) })
	enginetest.CommitHeard(t, enginetest.Commits{Driver: Driver{}, URL: u.String(), Schema: "dbselect", Name: "commit_heard", ID: "_id", Begin: "startTransaction()",
		Sent: func(sent []byte) bool { return bytes.Contains(sent, []byte("commitTransaction")) }})
}
