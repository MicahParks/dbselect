package sqlite

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"zombiezen.com/go/sqlite"

	"github.com/MicahParks/dbselect/internal/engine"
)

// shellCommand starts the server's sqlite3. It is the same for every file and holds nothing a login shell, be it sh,
// bash, zsh, fish, or csh, would expand within single quotes: what is a customer's is read from standard input, a
// line of a token, a mode, the file's path as printf's %b reads it, and its URI.
//
// The answer is a line of the token and what was found. safe is a -safe that holds, which a shell before 3.40.1 may
// lack: it let writefile() through.
const shellCommand = `exec /bin/sh -c '` +
	`IFS=" " read -r t m p u || exit 1; ` +
	`a() { echo "$t $*"; }; ` +
	`cd 2>/dev/null; ` +
	`PATH="$PATH:/usr/bin:/usr/local/bin:/opt/homebrew/bin:/usr/pkg/bin:/opt/bin"; export PATH; ` +
	`f=$(printf "%bx" "$p"); f=${f%x}; ` +
	`command -v sqlite3 >/dev/null 2>&1 || { a missing; exit 0; }; ` +
	`[ -e "$f" ] || { a absent; exit 0; }; ` +
	`[ -d "$f" ] && { a directory; exit 0; }; ` +
	`[ -r "$f" ] || { a unreadable; exit 0; }; ` +
	`s=; k=plain; ` +
	`if sqlite3 -safe -version >/dev/null 2>&1; then s="-safe -nonce $t"; k=unsafe; ` +
	`sqlite3 -batch -init /dev/null -safe :memory: "SELECT writefile(NULL,NULL)" >/dev/null 2>&1 || k=safe; fi; ` +
	`[ "$m" = ro ] && s="$s -readonly"; ` +
	`d=${f%/*}; w=fixed; [ -w "$f" ] && { [ -L "$f" ] || [ -w "${d:-/}" ]; } && w=writable; ` +
	`a ok $$ $k $w $(sqlite3 -version); ` +
	`exec sqlite3 -batch -init /dev/null $s "$u"'`

// oldestShell is the earliest sqlite3 a file is opened with: one before it reads a misspelt column in double quotes
// as text, and lets a view or a trigger the file holds write files.
var oldestShell = [3]int{3, 31, 0}

const (
	// greeting bounds what a server prints before the command's own answer, as a login shell's startup file may.
	greeting = 64 << 10
	// answerLimit bounds a line that is no result's, and what the shell says on its error output about one statement;
	// valueLimit, a value as it is written, about what SQLite can hold; columnLimit, a row, as SQLite does.
	answerLimit = 1 << 20
	valueLimit  = 1 << 30
	columnLimit = 32767
	// interruptFor is how long an interrupted statement has to end before it is killed.
	interruptFor = 2 * time.Second
	closeFor     = 2 * time.Second
)

// process is a shell command running where the file is.
type process interface {
	io.Writer
	Out() io.Reader
	Err() io.Reader
	Exited() <-chan struct{}
	// Signal asks for INT or KILL. pid is the process's own.
	Signal(ctx context.Context, name string, pid int)
	// End closes its standard input.
	End()
	Close()
}

type starter func(ctx context.Context, command string) (process, error)

// lostError is a session that ended with no answer to what it was asked.
type lostError struct{ message string }

func (e *lostError) Error() string { return e.message }

func (e *lostError) Unwrap() error { return engine.ErrConnectionLost }

// shell is one sqlite3 on the server, asked one statement at a time.
type shell struct {
	p        process
	out      *bufio.Reader
	err      *bufio.Reader
	token    string
	pid      int
	version  [3]int
	server   string
	readOnly bool
	// safe holds the shell to its database, and sandboxed is a -safe there is, whether or not it holds.
	safe, sandboxed bool
	// writable is a file this user may write, and its directory, where SQLite keeps the journal.
	writable bool
	// bits is a function that gives a float's bytes, which the shell has from 3.34: what it writes a float as is off by
	// the last digit in some versions after.
	bits bool
	// asked counts the syncs written, and answered those read.
	asked, answered int
	vetted          vetted
	// open is a transaction, as last read, which keeper hears of.
	open   bool
	keeper *keeper
	// stopped is a statement its caller gave up, whose session ends with it.
	stopped atomic.Bool
	// commits is a statement that may commit, and endedWell one that the shell has said ended well.
	commits, endedWell bool
	// ended is why the session answers nothing more.
	ended error
}

func newToken() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	return "dbselect_" + hex.EncodeToString(raw)
}

// farPath is a path on the server, as typed: from the root, else from the user's home directory.
func farPath(typed string) (string, error) {
	file := typed
	switch {
	case file == "" || file == "~" || file == "~/":
		return "", engine.ErrNoTarget
	case strings.HasPrefix(file, "~/"):
		file = "./" + file[2:]
	case strings.HasPrefix(file, "~"):
		return "", fmt.Errorf("%w: %s names another user's home directory: write the path from /", errFile, typed)
	case !strings.HasPrefix(file, "/"):
		file = "./" + file
	}
	if strings.IndexByte(file, 0) >= 0 {
		return "", fmt.Errorf("%w: a path holds no zero byte", errFile)
	}
	return file, nil
}

// octal is a path as printf's %b writes it, and uri as SQLite opens it, both of characters no shell reads.
func octal(path string) string {
	var b strings.Builder
	for i := range len(path) {
		fmt.Fprintf(&b, `\0%03o`, path[i])
	}
	return b.String()
}

func uri(path string, readOnly bool) string {
	var b strings.Builder
	b.WriteString("file:")
	if strings.HasPrefix(path, "/") {
		b.WriteString("//")
	}
	for i := range len(path) {
		c := path[i]
		if identifierByte(c) && c < 0x80 && c != '$' || c == '/' || c == '.' || c == '-' {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	if readOnly {
		return b.String() + "?mode=ro"
	}
	return b.String() + "?mode=rw"
}

// openShell starts sqlite3 on typed, a path on the server. SQLite creates no file: the URI's mode forbids it.
func openShell(ctx context.Context, start starter, typed string, readOnly bool) (*shell, error) {
	file, err := farPath(typed)
	if err != nil {
		return nil, err
	}
	p, err := start(ctx, shellCommand)
	if err != nil {
		return nil, err
	}
	s := shellOn(p)
	s.readOnly = readOnly
	stop := context.AfterFunc(ctx, p.Close)
	err = s.greet(typed, file)
	if !stop() {
		err = context.Cause(ctx)
	}
	if err != nil {
		p.Close()
		return nil, err
	}
	return s, nil
}

func shellOn(p process) *shell {
	return &shell{p: p, out: bufio.NewReaderSize(p.Out(), 64<<10), err: bufio.NewReader(p.Err()), token: newToken(),
		vetted: vetted{databases: []string{"main"}, versions: map[string]string{}}}
}

func (s *shell) greet(typed, file string) error {
	mode := "rw"
	if s.readOnly {
		mode = "ro"
	}
	// A server that ran something else may have left before it read this: what it said tells.
	_, _ = fmt.Fprintf(s.p, "%s %s %s %s\n", s.token, mode, octal(file), uri(file, s.readOnly))
	var before strings.Builder
	var answer []string
	for {
		line, err := readLine(s.out, greeting)
		if rest, ok := strings.CutPrefix(line, s.token+" "); ok && err == nil {
			answer = strings.Fields(rest)
			break
		}
		before.WriteString(line)
		if err != nil || before.Len() > greeting {
			if !errors.Is(err, io.EOF) {
				s.p.Close()
			}
			said, _ := io.ReadAll(io.LimitReader(s.err, 2048))
			words := strings.TrimSpace(before.String() + string(said))
			if words == "" {
				words = "it said nothing"
			}
			return fmt.Errorf("%w: the SSH server ran no command for this user, which a file there needs (/bin/sh and sqlite3): %.300s", errFile, words)
		}
	}
	switch answer[0] {
	case "missing":
		return fmt.Errorf("%w: the server has no sqlite3 this user can run, and dbSelect reads the file with the server's own; it installs nothing there. Install its package and connect again: sudo apt install sqlite3, sudo dnf install sqlite, or apk add sqlite", errFile)
	case "absent":
		return fmt.Errorf("%w: there is no file at %s on the server that this user can see, and sqlite3 would make an empty database there", errFile, typed)
	case "directory":
		return fmt.Errorf("%w: %s is a directory on the server", errFile, typed)
	case "unreadable":
		return fmt.Errorf("%w: this user may not read %s on the server: sign in as one that may, since dbSelect does not use sudo", errFile, typed)
	}
	if answer[0] != "ok" || len(answer) < 5 {
		return fmt.Errorf("%w: the server's sqlite3 gave no version", errFile)
	}
	s.pid, _ = strconv.Atoi(answer[1])
	s.safe, s.sandboxed = answer[2] == "safe", answer[2] != "plain"
	s.writable = answer[3] == "writable"
	s.server = answer[4]
	for i, part := range strings.SplitN(s.server, ".", 3) {
		s.version[i], _ = strconv.Atoi(part)
	}
	if !s.atLeast(oldestShell) {
		return fmt.Errorf("%w: the server's sqlite3 is %s, and dbSelect needs %d.%d or later", errFile, s.server, oldestShell[0], oldestShell[1])
	}
	quote := ".mode quote"
	if s.atLeast([3]int{3, 50, 0}) {
		quote += " --escape off"
	}
	setup := []string{
		".bail off", ".echo off", ".explain off", ".eqp off", ".changes off", ".stats off", ".timer off",
		quote, ".headers on", ".timeout " + strconv.FormatInt(busyFor.Milliseconds(), 10),
	}
	if s.atLeast([3]int{3, 29, 0}) {
		setup = append(setup, ".dbconfig dqs_dml off", ".dbconfig dqs_ddl off")
	}
	setup = append(setup, "PRAGMA foreign_keys = ON;", "SELECT hex(ieee754_to_blob(1.0));")
	if err := s.write(strings.Join(setup, "\n") + "\n" + s.sync()); err != nil {
		return err
	}
	for {
		line, err := readLine(s.out, answerLimit)
		if err != nil {
			return s.broke(err)
		}
		if line == s.next()+"\n" {
			break
		}
		s.bits = s.bits || line == "'3FF0000000000000'\n"
	}
	_, err := s.said()
	return err
}

func (s *shell) atLeast(v [3]int) bool {
	for i := range v {
		if s.version[i] != v[i] {
			return s.version[i] > v[i]
		}
	}
	return true
}

func (s *shell) mark(n int) string {
	return "#" + s.token + "_" + strconv.Itoa(n)
}

// next is the mark the shell's output holds next.
func (s *shell) next() string {
	return s.mark(s.answered + 1)
}

// sync asks for a mark on each of the shell's outputs: a line on the one that holds rows, and on the one that holds
// errors, the refusal of a command it does not have.
func (s *shell) sync() string {
	s.asked++
	mark := s.mark(s.asked)
	return ".print " + mark + "\n." + mark[1:] + "\n"
}

func (s *shell) write(input string) error {
	if _, err := io.WriteString(s.p, input); err != nil {
		return s.lost()
	}
	return nil
}

// said is what the shell wrote to its error output up to the last sync's mark, or to its end.
func (s *shell) said() (string, error) {
	mark := `"` + s.next()[1:] + `"`
	var out strings.Builder
	for {
		line, err := readLine(s.err, answerLimit-out.Len())
		if at := strings.Index(line, "Error: unknown command"); at >= 0 && strings.Contains(line, mark) {
			out.WriteString(line[:at])
			s.answered++
			return out.String(), nil
		}
		out.WriteString(line)
		if err != nil {
			return out.String(), s.broke(err)
		}
	}
}

var errFlood = errors.New("more than is read at once")

// readLine is the next line of r with its end, or errFlood and its start where it is longer than limit.
func readLine(r *bufio.Reader, limit int) (string, error) {
	var b strings.Builder
	for {
		part, err := r.ReadSlice('\n')
		if b.Len()+len(part) > limit {
			b.Write(part[:max(limit-b.Len(), 0)])
			return b.String(), errFlood
		}
		b.Write(part)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return b.String(), err
		}
	}
}

// broke is why an output of the shell's can be read no further. One that floods it is left.
func (s *shell) broke(err error) error {
	if errors.Is(err, errFlood) && s.ended == nil {
		s.ended = &lostError{"the server's sqlite3 wrote more at once than SQLite can hold, so dbSelect closed the connection to it: a transaction that was open there is rolled back"}
		s.p.Close()
	}
	return s.lost()
}

// unsafe is what the shell says as it leaves on what -safe forbids.
var unsafe = regexp.MustCompile(`(?m)^line \d+: (cannot .*) in safe mode$`)

// lost is why the session ended, read from what it last said.
func (s *shell) lost() error {
	if s.ended == nil {
		s.ended = &lostError{"the connection to the server's sqlite3 was lost: a transaction that was open there is rolled back"}
		s.keeper.hold(s, false)
	}
	return s.ended
}

var (
	complaint = regexp.MustCompile(`(?s)^(?:Parse error|Runtime error|Error)(?: near line \d+)?:(?: near line \d+:)?(?: in prepare,| stepping,)? (.*)$`)
	coded     = regexp.MustCompile(`(?s)^(.*) \((\d+)\)$`)
	// pointed is the end of a complaint that shows where in the statement it is.
	pointed = regexp.MustCompile(`(?s)^(.*)\n  ([^\n]*)\n([^\n]*?)(?:\^--- error here|error here ---\^)$`)
)

// resultCodes are the codes of the messages SQLite has one of, since a shell gives a code only from 3.37 to 3.52. One
// message serves a primary key and a unique constraint.
var resultCodes = map[string]sqlite.ResultCode{
	"FOREIGN KEY constraint failed":          sqlite.ResultConstraintForeignKey,
	"UNIQUE constraint failed":               sqlite.ResultConstraint,
	"NOT NULL constraint failed":             sqlite.ResultConstraintNotNull,
	"CHECK constraint failed":                sqlite.ResultConstraintCheck,
	"datatype mismatch":                      sqlite.ResultMismatch,
	"database is locked":                     sqlite.ResultBusy,
	"database table is locked":               sqlite.ResultLocked,
	"attempt to write a readonly database":   sqlite.ResultReadOnly,
	"interrupted":                            sqlite.ResultInterrupt,
	"disk I/O error":                         sqlite.ResultIOErr,
	"database or disk is full":               sqlite.ResultFull,
	"file is not a database":                 sqlite.ResultNotADB,
	"file is encrypted or is not a database": sqlite.ResultNotADB,
	"database disk image is malformed":       sqlite.ResultCorrupt,
	"unable to open database file":           sqlite.ResultCantOpen,
	"not authorized":                         sqlite.ResultAuth,
	"string or blob too big":                 sqlite.ResultTooBig,
}

// complained is the refusal in what the shell said of st, or nil where it said nothing.
func complained(said string, st shellText) error {
	said = strings.TrimRight(said, "\n")
	if said == "" {
		return nil
	}
	out := &refusal{code: sqlite.ResultError, message: said}
	if m := complaint.FindStringSubmatch(said); m != nil {
		out.message = m[1]
	}
	if m := pointed.FindStringSubmatch(out.message); m != nil {
		out.message = m[1]
		flat := strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == '\t' || r == '\f' {
				return ' '
			}
			return r
		}, st.text)
		// The mark stands under the byte, or before it where it is far to the right.
		column := len(m[3]) - 2
		if strings.HasSuffix(said, "---^") {
			column += len("error here ---")
		}
		shown := strings.TrimSuffix(m[2], ";")
		if at := strings.Index(flat, shown); at >= 0 && strings.LastIndex(flat, shown) == at && column >= 0 && at+column <= len(st.text) {
			out.position = uint32(utf8.RuneCountInString(st.text[:at+column])) + 1
		}
	}
	if m := coded.FindStringSubmatch(out.message); m != nil {
		if n, err := strconv.Atoi(m[2]); err == nil {
			out.message, out.code = m[1], sqlite.ResultCode(n)
		}
	}
	if out.message == `near ";": syntax error` && strings.Count(st.text, ";") == 1 {
		// The semicolon is dbSelect's.
		out.message, out.position = "incomplete input", 0
	}
	if out.position == 0 && strings.HasSuffix(out.message, "syntax error") {
		out.position = misspelt(st.text, out.message)
	}
	subject, _, _ := strings.Cut(out.message, ": ")
	if code, ok := resultCodes[subject]; ok {
		out.code = code
	}
	return out
}

// misspelt is where the app's own SQLite finds the syntax error a shell before 3.39 gives no place for.
func misspelt(query, message string) uint32 {
	raw, err := openConn(":memory:", sqlite.OpenReadWrite)
	if err != nil {
		return 0
	}
	defer func() { _ = closeConn(raw) }()
	stmt, _, err := raw.PrepareTransient(query)
	if err == nil {
		_ = stmt.Finalize()
		return 0
	}
	var found *refusal
	if errors.As(refused(err, query), &found) && found.message == message {
		return found.position
	}
	return 0
}

// value is one column of a row as the shell writes it: nil, text, bytes, or a number.
type value struct {
	class string
	text  string
	bytes []byte
	float float64
}

var errOutput = errors.New("the server's sqlite3 wrote a result dbSelect cannot read")

// row reads the next line of a result, or nil at the sync's mark.
func (s *shell) row(into []value) ([]value, error) {
	first, err := s.out.Peek(1)
	if err != nil {
		return nil, s.lost()
	}
	if first[0] == '#' {
		line, err := readLine(s.out, answerLimit)
		if err != nil {
			return nil, s.broke(err)
		}
		if line != s.next()+"\n" {
			return nil, fmt.Errorf("%w: %.80q", errOutput, line)
		}
		return nil, nil
	}
	into = into[:0]
	for {
		v, last, err := s.value()
		if err != nil {
			return nil, err
		}
		into = append(into, v)
		if last {
			return into, nil
		}
		if len(into) == columnLimit {
			return nil, s.broke(errFlood)
		}
	}
}

func (s *shell) value() (value, bool, error) {
	first, err := s.out.ReadByte()
	if err != nil {
		return value{}, false, s.lost()
	}
	if first == '\'' {
		var b bytes.Buffer
		for {
			part, err := s.out.ReadSlice('\'')
			if b.Len()+len(part) > valueLimit {
				return value{}, false, s.broke(errFlood)
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				b.Write(part)
				continue
			}
			if err != nil {
				return value{}, false, s.lost()
			}
			b.Write(part[:len(part)-1])
			next, err := s.out.ReadByte()
			if err != nil {
				return value{}, false, s.lost()
			}
			switch next {
			case '\'':
				b.WriteByte('\'')
				continue
			case ',', '\n':
				return value{class: "TEXT", text: b.String()}, next == '\n', nil
			}
			return value{}, false, fmt.Errorf("%w: %q after a text", errOutput, next)
		}
	}
	var b bytes.Buffer
	b.WriteByte(first)
	for {
		c, err := s.out.ReadByte()
		if err != nil {
			return value{}, false, s.lost()
		}
		if c == ',' || c == '\n' {
			v, err := plain(b.String())
			return v, c == '\n', err
		}
		if b.Len() == valueLimit {
			return value{}, false, s.broke(errFlood)
		}
		b.WriteByte(c)
	}
}

// plain is a value written without quotes, or a blob.
func plain(written string) (value, error) {
	if written == "NULL" {
		return value{}, nil
	}
	if len(written) > 2 && (written[0] == 'x' || written[0] == 'X') && written[1] == '\'' && written[len(written)-1] == '\'' {
		raw, err := hex.DecodeString(written[2 : len(written)-1])
		if err != nil {
			return value{}, fmt.Errorf("%w: %w", errOutput, err)
		}
		return value{class: "BLOB", bytes: raw}, nil
	}
	if _, err := strconv.ParseInt(written, 10, 64); err == nil {
		return value{class: "INTEGER", text: written}, nil
	}
	f, err := strconv.ParseFloat(written, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) || math.IsNaN(f) {
		return value{}, fmt.Errorf("%w: %.80q", errOutput, written)
	}
	return value{class: "REAL", float: f}, nil
}

// own is the app's own SQLite, which writes a float as text as it does for a file here, whatever the server's: one
// before 3.53 stops at the 15th digit.
var own floats

type floats struct {
	mu    sync.Mutex
	conn  *sqlite.Conn
	stmts map[string]*sqlite.Stmt
}

func (o *floats) text(query string, f float64) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	plain := strconv.FormatFloat(f, 'g', -1, 64)
	if o.conn == nil {
		conn, err := openConn(":memory:", sqlite.OpenReadWrite)
		if err != nil {
			return plain
		}
		o.conn, o.stmts = conn, map[string]*sqlite.Stmt{}
	}
	stmt := o.stmts[query]
	if stmt == nil {
		var err error
		if stmt, _, err = o.conn.PrepareTransient(query); err != nil {
			return plain
		}
		o.stmts[query] = stmt
	}
	stmt.BindFloat(1, f)
	defer func() { _ = stmt.Reset() }()
	if row, err := stmt.Step(); err != nil || !row {
		return plain
	}
	return stmt.ColumnText(0)
}

// ieee is the float of ieee754_to_blob's bytes.
func ieee(raw []byte) (float64, bool) {
	if len(raw) != 8 {
		return 0, false
	}
	return math.Float64frombits(binary.BigEndian.Uint64(raw)), true
}

// probe is a statement that does nothing out of a transaction and is refused in one.
const probe = "PRAGMA temp.synchronous = 2;"

const inTransaction = "inside a transaction"

// ask sends st, and after it what tells whether it left a transaction open, then also.
func (s *shell) ask(st shellText, also string) error {
	if s.ended != nil {
		return s.ended
	}
	var b strings.Builder
	if s.sandboxed && !s.readOnly && (st.verb() == "VACUUM" || st.verb() == "ATTACH") {
		// -safe takes both for a file of another name, and allows what follows this.
		b.WriteString(".nonce " + s.token + "\n")
	}
	b.WriteString(st.text + "\n" + s.sync() + probe + "\n" + s.sync())
	if also != "" {
		b.WriteString(also + "\n" + s.sync())
	}
	return s.write(b.String())
}

// finish reads what the shell said of st, whose rows are read to their end, and the transaction it left.
func (s *shell) finish(st shellText) error {
	said, err := s.said()
	if err != nil {
		if m := unsafe.FindStringSubmatch(said); m != nil {
			return &refusal{code: sqlite.ResultAuth, message: m[1] + " here"}
		}
		if s.interrupted(said) {
			return &refusal{code: sqlite.ResultInterrupt, message: "interrupted"}
		}
		return err
	}
	refused := complained(said, st)
	s.endedWell = refused == nil
	said, err = s.passed()
	if err != nil {
		if refused == nil {
			return err
		}
		return refused
	}
	s.open = strings.Contains(said, inTransaction)
	s.keeper.hold(s, s.open)
	s.vetted.within = s.vetted.within && s.open
	return refused
}

// why is what ended st's rows with err: what the shell said as it left, else err. A session whose output cannot be read
// is of no more use.
func (s *shell) why(st shellText, err error) error {
	if !errors.Is(err, engine.ErrConnectionLost) {
		s.interrupt()
		_ = s.lost()
		return err
	}
	return s.finish(st)
}

// passed reads past a statement's rows and returns what the shell said of it.
func (s *shell) passed() (string, error) {
	for {
		row, err := s.row(nil)
		if err != nil {
			return "", err
		}
		if row == nil {
			return s.said()
		}
	}
}

func (s *shell) interrupted(said string) bool {
	var refused *refusal
	return errors.As(complained(said, shellText{}), &refused) && refused.code == sqlite.ResultInterrupt
}

// interrupt ends the statement that runs, and the session with it: the shell leaves once it is interrupted. It
// returns when the process has ended, or could not be ended.
func (s *shell) interrupt() { s.interruptIn(interruptFor) }

// interruptIn is interrupt for a statement that has wait to end before it is killed.
func (s *shell) interruptIn(wait time.Duration) {
	defer s.p.Close()
	// One waiting for input is not woken by a signal, and one that runs a statement reads its input after it.
	s.p.End()
	for _, name := range []string{"INT", "KILL"} {
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		s.p.Signal(ctx, name, s.pid)
		select {
		case <-s.p.Exited():
			cancel()
			return
		case <-ctx.Done():
		}
		cancel()
	}
}

// close ends the session, which rolls back what is open.
func (s *shell) close() {
	if s.ended == nil {
		s.ended = &lostError{"the connection is closed"}
		s.keeper.hold(s, false)
	}
	s.p.End()
	select {
	case <-s.p.Exited():
	case <-time.After(closeFor):
		s.interrupt()
	}
	s.p.Close()
}
