package mongodb

import (
	"context"
	"errors"
	"slices"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/MicahParks/dbselect/internal/engine"
)

// ReadOnlyLoginScript writes the createUser that makes a login of the admin database, where a login of the fields
// signs in, with the read role on each user database there is and on the connection's: the role takes the
// collections made later too.
func (d *DB) ReadOnlyLoginScript(ctx context.Context, login engine.Login) (string, error) {
	if login.Username == "" {
		return "", errors.New("a login needs a name")
	}
	databases, err := engine.UserSchemas(ctx, d)
	if err != nil {
		return "", err
	}
	if !slices.Contains(databases, d.info.Database) {
		databases = append(databases, d.info.Database)
	}
	roles := bson.A{}
	for _, database := range databases {
		roles = append(roles, bson.D{{Key: "role", Value: "read"}, {Key: "db", Value: database}})
	}
	cmd := bson.D{{Key: "createUser", Value: login.Username}, {Key: "pwd", Value: login.Password}, {Key: "roles", Value: roles}}
	return strings.Join([]string{
		"// Run as a login that may create users. The read role reads every collection of its database, those made later too.",
		`db.getSiblingDB("admin").runCommand(` + shell(rawOf(cmd)) + `)`,
	}, "\n"), nil
}
