package config

import (
	"errors"
	"testing"
)

func TestImportedFrom(t *testing.T) {
	entry := func(change func(*Connection)) Connection {
		c := Connection{Name: "a", Engine: "postgresql", Host: "db.internal", Database: "app", ImportedFrom: ImportDBeaver}
		change(&c)
		return c
	}
	tests := map[string]struct {
		entry   Connection
		want    string
		invalid bool
	}{
		"no username and no password": {entry: entry(func(*Connection) {}), want: ImportDBeaver},
		"a password in the file": {entry: entry(func(c *Connection) {
			c.Username, c.Password = "reader", "hunter2"
		})},
		"a password in the keyring": {entry: entry(func(c *Connection) {
			c.Username, c.PasswordStore = "reader", PasswordStoreKeyring
		})},
		"a tunnel's password missing": {entry: entry(func(c *Connection) {
			c.Username, c.Password, c.SSH = "reader", "hunter2", &SSH{Host: "bastion", Password: &SSHPassword{}}
		}), want: ImportDBeaver},
		"a password and no username": {entry: entry(func(c *Connection) { c.Password = "hunter2" }), invalid: true},
		"no tool of that name":       {entry: entry(func(c *Connection) { c.ImportedFrom = "other" }), invalid: true},
		"not imported":               {entry: entry(func(c *Connection) { c.ImportedFrom = "" }), invalid: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := tt.entry.Checked()
			if errors.Is(err, ErrInvalid) != tt.invalid {
				t.Fatalf("err = %v, want invalid %v", err, tt.invalid)
			}
			if err == nil && (got.ImportedFrom != tt.want || got.Port != 5432) {
				t.Errorf("importedFrom %q on port %d, want %q on 5432", got.ImportedFrom, got.Port, tt.want)
			}
		})
	}
}
