package mysql

import (
	"context"
	"errors"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

func (d *DB) ReadOnlyLoginScript(ctx context.Context, login engine.Login) (string, error) {
	databases := []string{d.info.Database}
	if d.info.Database == "" {
		var err error
		if databases, err = engine.UserSchemas(ctx, d); err != nil {
			return "", err
		}
	}
	return loginScript(login, databases)
}

// loginScript makes an account that signs in from any host and reads the tables and views of each database. A
// backslash is refused: under NO_BACKSLASH_ESCAPES a string reads it as itself, else as an escape.
func loginScript(login engine.Login, databases []string) (string, error) {
	if strings.Contains(login.Username+login.Password, `\`) {
		return "", errors.New("a backslash reads differently under MySQL's NO_BACKSLASH_ESCAPES mode: choose a name and a password without one")
	}
	account := engine.Literal(login.Username) + "@'%'"
	var b strings.Builder
	b.WriteString("CREATE USER " + account + " IDENTIFIED BY " + engine.Literal(login.Password) + ";\n")
	for _, database := range databases {
		b.WriteString("GRANT SELECT, SHOW VIEW ON " + quote(database) + ".* TO " + account + ";\n")
	}
	return b.String(), nil
}
