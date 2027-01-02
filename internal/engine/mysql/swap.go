package mysql

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/MicahParks/dbselect/internal/engine"
)

// The server's refusals that a swap tells apart.
const (
	lockWaitTimeout = 1205
	noTable         = 1146
	notPreparable   = 1295
	needsPrivilege  = 1227
	tablePrivilege  = 1142
)

const (
	// lockFor ends a session whose client is gone, in seconds: the server learns that from nothing else, and the lock
	// on the table would hold until it did.
	lockFor = 60
	// stepFor is how long, in seconds, a statement of a swap waits for what another session holds.
	stepFor = 10
)

// trialPrefix begins the name of an object made to try a source, which a server that stopped there leaves behind.
const trialPrefix = "dbselect_try_"

// newTrial is a name for one.
func newTrial() string {
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	return trialPrefix + hex.EncodeToString(suffix)
}

// swap replaces an object that the server replaces no other way than by a drop and a CREATE, each committed as it runs.
type swap struct {
	// name is the object as an error names it, and kept what it says once the old one is back.
	name, kept string
	// session readies the connection for the new source, and was for the old.
	session, was madeUnder
	// lock takes the table, so that nothing is written while the object is gone. Empty, the login may not.
	lock string
	// ready looks at what the lock holds still, right before the drop.
	ready func(ctx context.Context, conn *sql.Conn) error
	// trial shows that the server takes the source, on a copy that drop drops. making drops the old one with its first
	// statement and makes the new one with its second, and what follows may run twice. restore makes the old one again
	// with its first, and what follows may run twice too.
	trial, making, restore []string
	drop                   string
	// note is said on a copy that stays until the last of making, for whoever finds it where that never ran. Empty, the
	// trial's last statement is drop.
	note string
	// apart reports, after the trial, a new source that what follows it must not be sent with.
	apart func(ctx context.Context, conn *sql.Conn) (bool, error)
	// standing says which of the two the database has.
	standing func(ctx context.Context, conn *sql.Conn) (standing, error)
}

// standing is what a swap left.
type standing int

const (
	neither standing = iota
	oldStands
	newStands
)

// madeUnder is what a stored program keeps of the session that made it. An empty character set is the session's own.
type madeUnder struct {
	charset, collation string
	// setup are the statements that set the rest.
	setup []string
}

// set readies a session, whose text is utf8mb4 until then.
func (m madeUnder) set(ctx context.Context, conn *sql.Conn) error {
	if m.charset != "" {
		if _, err := conn.ExecContext(ctx, sessionCharset(m.charset, m.collation)); err != nil {
			return err
		}
	}
	for _, st := range m.setup {
		if _, err := conn.ExecContext(ctx, st); err != nil {
			return err
		}
	}
	return nil
}

// encoded are texts as the character set charset writes them, none where it cannot write one of them.
func encoded(ctx context.Context, conn *sql.Conn, charset string, texts []string) ([]string, bool, error) {
	if charset == "" {
		return texts, true, nil
	}
	out := make([]string, len(texts))
	there := "CONVERT(? USING " + charset + ")"
	for i, text := range texts {
		var bytes []byte
		var same bool
		err := conn.QueryRowContext(ctx, "SELECT CAST("+there+" AS BINARY), CAST(CONVERT("+there+" USING utf8mb4) AS BINARY) = CAST(CONVERT(? USING utf8mb4) AS BINARY)", text, text, text).Scan(&bytes, &same)
		if err != nil || !same {
			return nil, false, err
		}
		out[i] = string(bytes)
	}
	return out, true, nil
}

// onSeveral runs fn on a connection of its own whose statements may hold several.
func (d *DB) onSeveral(ctx context.Context, fn func(conn *sql.Conn) error) error {
	db := sql.OpenDB(d.several)
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return fn(conn)
}

// oneStatement is the server's refusal of a text that is not one statement, which the connection of a swap would run
// whole. The server prepares no CREATE of a program, and reads it before it says so.
func oneStatement(ctx context.Context, conn *sql.Conn, text string) error {
	st, err := conn.PrepareContext(ctx, text)
	if err == nil {
		return st.Close()
	}
	var refused *mysql.MySQLError
	if errors.As(err, &refused) && refused.Number == notPreparable {
		return nil
	}
	return err
}

// sendWhole sends statements as one text, which the server runs to its end, or to the first it refuses, though the app
// be gone by then. It returns the place of the one refused, or -1 where the answer was lost. The server may keep the
// semicolon after a CREATE as the source's own: nothing follows the last.
func sendWhole(ctx context.Context, conn *sql.Conn, statements []string) (int, error) {
	var text strings.Builder
	fmt.Fprintf(&text, "SET SESSION lock_wait_timeout = %d", stepFor)
	for i, st := range statements {
		// What ends the statement before is on a line of its own, out of a comment that ends it.
		fmt.Fprintf(&text, "\n;\nSET @dbselect_at = %d;\n%s", i, st)
	}
	_, err := conn.ExecContext(context.WithoutCancel(ctx), text.String())
	var refused *mysql.MySQLError
	if err == nil || !errors.As(err, &refused) {
		return -1, err
	}
	at := -1
	if asked := conn.QueryRowContext(context.WithoutCancel(ctx), "SELECT @dbselect_at").Scan(&at); asked != nil {
		return -1, err
	}
	return at, err
}

// swap replaces the object, or leaves the old one. Each statement before the drop may be refused, and the wait for the
// lock stopped. From the drop on nothing is asked of the app, and a source refused all the same has the old one back.
func (d *DB) swap(ctx context.Context, s swap) error {
	ctx, end := outlasting(ctx)
	defer end()
	var cause error
	var session int64
	var settled, unsure, copied bool
	// left drops the copy, and reports one it could not.
	left := func(conn *sql.Conn) bool {
		_, err := conn.ExecContext(context.WithoutCancel(ctx), s.drop)
		return err != nil
	}
	err := d.onSeveral(ctx, func(conn *sql.Conn) error {
		steps := slices.Concat(s.trial, s.making)
		texts, taken, err := encoded(ctx, conn, s.session.charset, steps)
		if err != nil {
			return err
		}
		if !taken {
			// The source holds what the old one's character set does not.
			s.session.charset, s.session.collation = "", ""
			texts = steps
		}
		if err := conn.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&session); err != nil {
			return err
		}
		if err := s.session.set(ctx, conn); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET SESSION wait_timeout = %d", lockFor)); err != nil {
			return err
		}
		if err := oneStatement(ctx, conn, texts[len(s.trial)+1]); err != nil {
			return &engine.RoutineRefused{Line: errorLine(err), Err: err}
		}
		if s.lock != "" {
			if _, err := conn.ExecContext(ctx, s.lock); err != nil {
				return &engine.RoutineRefused{What: "nothing was changed, since the table could not be locked", Err: err}
			}
		}
		if s.ready != nil {
			if err := s.ready(ctx, conn); err != nil {
				return err
			}
		}
		trial, making := texts[:len(s.trial)], texts[len(s.trial):]
		if at, err := sendWhole(ctx, conn, trial); err != nil {
			if at == 0 {
				return &engine.RoutineRefused{Line: errorLine(err), Err: err}
			}
			copied = left(conn) && at < 0
			return &engine.RoutineRefused{What: "the old source was kept", Err: err}
		}
		if s.note != "" {
			if _, err := conn.ExecContext(ctx, s.note); err != nil {
				// A copy that does not say what it is does not stay. One that the login may not drop ends the change.
				if _, err := conn.ExecContext(context.WithoutCancel(ctx), s.drop); err != nil {
					copied = true
					return &engine.RoutineRefused{What: "the old source was kept", Err: err}
				}
			}
		}
		packets := [][]string{making}
		if s.apart != nil {
			if apart, err := s.apart(ctx, conn); err != nil {
				copied = left(conn)
				return err
			} else if apart {
				packets = [][]string{making[:2], making[2:]}
			}
		}
		done := 0
		for _, packet := range packets {
			at, err := sendWhole(ctx, conn, packet)
			if err == nil {
				done += len(packet)
				continue
			}
			if at >= 0 {
				at += done
			}
			if at == 0 {
				copied = left(conn)
				return &engine.RoutineRefused{What: "the old source was kept", Err: err}
			}
			cause, unsure = err, at < 0
			if at > 1 {
				// The new one is there. What follows it was taken on the copy a moment before.
				settled, err = each(context.WithoutCancel(ctx), conn, "the new source was saved", making[at:])
				return err
			}
			if at == 1 {
				// The lock holds still, so nothing is written before the old one is back.
				if err := s.putBack(context.WithoutCancel(ctx), conn); err == nil {
					settled, copied = true, left(conn)
					return &engine.RoutineRefused{What: s.kept, Err: cause}
				}
			}
			return err
		}
		return nil
	})
	if copied {
		d.dropCopy(ctx, session, s.drop)
	}
	if cause == nil || settled {
		return err
	}
	return d.settle(ctx, s, session, cause, unsure)
}

// each runs the statements that follow a source, its grants, whatever becomes of the one before, and returns those
// refused. answered is false where the connection was lost.
func each(ctx context.Context, conn *sql.Conn, done string, statements []string) (answered bool, err error) {
	var refused []string
	var first error
	for _, st := range statements {
		_, err := conn.ExecContext(ctx, st)
		if err == nil {
			continue
		}
		if server := (*mysql.MySQLError)(nil); !errors.As(err, &server) {
			return false, err
		}
		refused, first = append(refused, st), cmp.Or(first, err)
	}
	if first == nil {
		return true, nil
	}
	return true, &engine.RoutineRefused{What: done + ", and this was refused after it: " + strings.Join(refused, "; "), Err: first}
}

// putBack makes the old one again.
func (s swap) putBack(ctx context.Context, conn *sql.Conn) error {
	if s.was.charset != "" {
		if _, err := conn.ExecContext(ctx, sessionCharset("utf8mb4", "utf8mb4_general_ci")); err != nil {
			return err
		}
	}
	texts, taken, err := encoded(ctx, conn, s.was.charset, s.restore)
	if err != nil {
		return err
	}
	if !taken {
		texts, s.was.charset, s.was.collation = s.restore, "", ""
	}
	if err := s.was.set(ctx, conn); err != nil {
		return err
	}
	for _, text := range texts {
		if _, err := conn.ExecContext(ctx, text); err != nil {
			return err
		}
	}
	return nil
}

// settle finds out on other connections what became of a swap whose connection was lost, or whose old object was not
// taken back, and puts the old one back where neither stands. cause is what ended the swap, and session where; unsure is
// one whose answer was lost.
func (d *DB) settle(ctx context.Context, s swap, session int64, cause error, unsure bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreFor)
	defer cancel()
	var last error
	for {
		var found standing
		var again error
		err := d.onSeveral(ctx, func(conn *sql.Conn) error {
			if err := ended(ctx, conn, session); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET SESSION wait_timeout = %d, lock_wait_timeout = %d", lockFor, stepFor)); err != nil {
				return err
			}
			if s.lock != "" {
				if _, err := conn.ExecContext(ctx, s.lock); err != nil {
					return err
				}
			}
			var err error
			if found, err = s.standing(ctx, conn); err != nil {
				return err
			}
			var answered bool
			switch found {
			case newStands:
				if answered, again = each(ctx, conn, "the new source was saved", s.making[2:]); !answered {
					return again
				}
				return nil
			case oldStands:
				// What put it back may have ended before its grants.
				if answered, again = each(ctx, conn, s.kept, s.restore[1:]); !answered {
					return again
				}
			default:
				if err := s.putBack(ctx, conn); err != nil {
					return err
				}
			}
			_, _ = conn.ExecContext(ctx, s.drop)
			return nil
		})
		if err == nil {
			switch found {
			case newStands:
				return again
			case oldStands:
				return cmp.Or(again, cause)
			}
			return &engine.RoutineRefused{What: s.kept, Err: cause}
		}
		if last == nil || ctx.Err() == nil {
			last = err
		}
		var refused *mysql.MySQLError
		if errors.As(err, &refused) && refused.Number != lockWaitTimeout {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			continue
		}
		break
	}
	return &engine.RoutineLost{Name: s.name, Source: strings.Join(s.restore, ";\n"), Err: cause, Restore: last, Unsure: unsure}
}

// ended waits for a session to end, whose connection is lost: the server may be running what it was sent.
func ended(ctx context.Context, conn *sql.Conn, session int64) error {
	for {
		var running int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE ID = ?", session).Scan(&running); err != nil || running == 0 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// dropCopy drops the copy of a trial whose connection was lost. One it can't drop does nothing, and the next change does.
func (d *DB) dropCopy(ctx context.Context, session int64, drop string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stepFor*time.Second)
	defer cancel()
	_ = d.onSeveral(ctx, func(conn *sql.Conn) error {
		if err := ended(ctx, conn, session); err != nil {
			return err
		}
		_, err := conn.ExecContext(ctx, drop)
		return err
	})
}

// clearTrials drops what a swap that the server never ended left: names are what it was made under.
func clearTrials(ctx context.Context, conn *sql.Conn, kind, schema string, names []string) {
	for _, name := range names {
		if isTrial(name) {
			_, _ = conn.ExecContext(ctx, "DROP "+kind+" IF EXISTS "+quote(schema, name))
		}
	}
}

func isTrial(name string) bool {
	rest, ok := strings.CutPrefix(name, trialPrefix)
	return ok && len(rest) == 8 && strings.Trim(rest, "0123456789abcdef") == ""
}
