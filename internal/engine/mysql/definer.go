package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

// unasked is an error of a question that the server did not refuse, whose answer is not known: a connection lost.
func unasked(err error) bool {
	return err != nil && (describe(err) == nil || sessionEnded(err))
}

// mayName reports a login that may make a program or a view of another's, definer as the catalog writes it. Told wrongly
// that it may, the server refuses what is made. That it may not is never guessed from a lost connection, for what is made
// then runs with the login's own rights.
func (d *DB) mayName(ctx context.Context, conn *sql.Conn, definer string) (bool, error) {
	show := "SHOW GRANTS"
	var role sql.NullString
	if !d.mariaDB() {
		// MySQL lists what an active role gives only when told its name.
		err := conn.QueryRowContext(ctx, "SELECT CURRENT_ROLE()").Scan(&role)
		if unasked(err) {
			return false, err
		}
		if err == nil && role.String != "" && role.String != "NONE" {
			show = "SHOW GRANTS FOR CURRENT_USER USING " + role.String
		}
	}
	var lost error
	given := func(show string, any ...string) (has, sure bool) {
		if lost != nil {
			return false, false
		}
		lines, err := texts(ctx, conn, show)
		if unasked(err) {
			lost = err
		}
		return slices.ContainsFunc(lines, func(line string) bool {
			g, err := parseGrant(line)
			return err == nil && g != nil && g.global && slices.ContainsFunc(g.privileges, func(p string) bool { return slices.Contains(any, p) })
		}), err == nil
	}
	major, _, _ := strings.Cut(d.info.ServerVersion, ".")
	if d.mariaDB() {
		gives := []string{"ALL PRIVILEGES", "SET USER"}
		if len(major) < 2 || major == "10" {
			gives = append(gives, "SUPER")
		}
		has, _ := given(show, gives...)
		return has, lost
	}
	if has, _ := given(show, "ALL PRIVILEGES", "SUPER", "SET_USER_ID", "SET_ANY_DEFINER"); !has {
		return false, lost
	}
	if has, _ := given(show, "ALL PRIVILEGES", "SYSTEM_USER"); has || major == "5" {
		return true, nil
	}
	// Only a system user names another.
	account, ok := accountOf(definer)
	if !ok {
		return false, lost
	}
	system, sure := given("SHOW GRANTS FOR "+account, "ALL PRIVILEGES", "SYSTEM_USER")
	return sure && !system, lost
}

// accountOf is a definer of the catalog's as a statement names it. A role of MariaDB's has no host.
func accountOf(definer string) (string, bool) {
	at := strings.LastIndexByte(definer, '@')
	if at < 0 || at == len(definer)-1 {
		return "", false
	}
	return engine.Literal(definer[:at]) + "@" + engine.Literal(definer[at+1:]), true
}

// viewDefiner is the clause that keeps a view's definer. It is empty for the login's own view, and where the login may
// not name its definer: warning then says whose rights the view runs with from then on.
func (d *DB) viewDefiner(ctx context.Context, schema, name string) (clause, warning string, err error) {
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = conn.Close() }()
	var definer, login, security string
	err = conn.QueryRowContext(ctx, "SELECT DEFINER, CURRENT_USER(), SECURITY_TYPE FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?", schema, name).Scan(&definer, &login, &security)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("failed to read the view's definer: %w", err)
	}
	if definer == login {
		return "", "", nil
	}
	names, err := d.mayName(ctx, conn, definer)
	if err != nil {
		return "", "", fmt.Errorf("failed to read whether this login may name the view's definer: %w", err)
	}
	if account, ok := accountOf(definer); ok && names {
		return "DEFINER = " + account + " ", "", nil
	}
	warning = fmt.Sprintf("The view %s is of %s, a login that this one may not name: it will be of %s", name, definer, login)
	if security != "INVOKER" {
		warning += ", and read its tables with the rights of that login"
	}
	return "", warning + ".", nil
}
